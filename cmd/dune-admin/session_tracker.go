package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	sessionObservationInterval = 15 * time.Second
	sessionMaxObservationGap   = 25 * time.Second
)

// sessionObservation is the canonical player_state row for an account. Native
// timestamps are hints, not a historical ledger: accept them only inside a
// bounded observation window and never use them to bridge an unknown outage.
type sessionObservation struct {
	accountID    int64
	online       bool
	loginAt      time.Time
	disconnectAt time.Time
}

// The same most-recent-login ordering used by the Players queries avoids
// treating stale duplicate account rows as additional online characters.
const sessionObservationSQL = `
	SELECT DISTINCT ON (account_id) account_id, COALESCE(online_status = 'Online', false),
		FLOOR(EXTRACT(EPOCH FROM last_login_time))::bigint,
		FLOOR(EXTRACT(EPOCH FROM last_avatar_activity))::bigint
	FROM dune.player_state
	WHERE account_id <> $1 AND player_pawn_id IS NOT NULL
	ORDER BY account_id, last_login_time DESC NULLS LAST, id DESC`

const sessionObservationFallbackSQL = `
	SELECT DISTINCT ON (account_id) account_id, COALESCE(online_status = 'Online', false),
		NULL::bigint, NULL::bigint
	FROM dune.player_state
	WHERE account_id <> $1 AND player_pawn_id IS NOT NULL
	ORDER BY account_id, last_login_time DESC NULLS LAST, id DESC`

func cmdFetchSessionObservations(ctx context.Context, pool *pgxpool.Pool) ([]sessionObservation, error) {
	rows, err := pool.Query(ctx, sessionObservationSQL, gmIdentityAccountID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42703" {
		// Older game schemas may not expose the disconnect timestamp. Keep
		// bounded observation-based tracking without guessing its value.
		rows, err = pool.Query(ctx, sessionObservationFallbackSQL, gmIdentityAccountID)
	}
	if err != nil {
		return nil, fmt.Errorf("fetch session observations: %w", err)
	}
	defer rows.Close()

	var observations []sessionObservation
	for rows.Next() {
		var o sessionObservation
		var login, disconnect sql.NullInt64
		if err := rows.Scan(&o.accountID, &o.online, &login, &disconnect); err != nil {
			return nil, fmt.Errorf("scan session observation: %w", err)
		}
		if login.Valid {
			o.loginAt = time.Unix(login.Int64, 0).UTC()
		}
		if disconnect.Valid {
			o.disconnectAt = time.Unix(disconnect.Int64, 0).UTC()
		}
		observations = append(observations, o)
	}
	return observations, rows.Err()
}

type openPlaySession struct {
	id        int64
	accountID int64
	start     time.Time
	last      time.Time
	legacy    bool
}

// duration_secs is also a durable checkpoint for open rows. No schema change
// is needed, and older releases can still read all completed session records.
func loadOpenPlaySessions(ctx context.Context, tx *sql.Tx, serverID int) ([]openPlaySession, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, account_id, started_at, duration_secs
		FROM play_sessions WHERE server_id = ? AND ended_at IS NULL
		ORDER BY account_id, id`, serverID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []openPlaySession
	for rows.Next() {
		var s openPlaySession
		var started string
		var duration sql.NullInt64
		if err := rows.Scan(&s.id, &s.accountID, &started, &duration); err != nil {
			return nil, err
		}
		s.start, err = time.Parse(time.RFC3339, started)
		if err != nil {
			return nil, fmt.Errorf("parse session start: %w", err)
		}
		s.last = s.start.Add(time.Duration(max(int64(0), duration.Int64)) * time.Second)
		s.legacy = !duration.Valid
		out = append(out, s)
	}
	return out, rows.Err()
}

// Recover only the contiguous prefix of legacy snapshots for an open session.
// Closed historical records are never rewritten automatically.
func legacySessionCheckpoint(ctx context.Context, tx *sql.Tx, serverID int, s openPlaySession, now time.Time) (time.Time, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT snapped_at FROM stat_snapshots
		WHERE server_id = ? AND account_id = ? AND snapped_at >= ? AND snapped_at <= ?
		ORDER BY snapped_at LIMIT 2016`, serverID, s.accountID, s.start.UTC().Format(time.RFC3339), now.Format(time.RFC3339))
	if err != nil {
		return s.start, err
	}
	defer func() { _ = rows.Close() }()
	last := s.start
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return last, err
		}
		at, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return last, err
		}
		if at.Sub(last) > 6*time.Minute {
			break
		}
		if at.After(last) {
			last = at
		}
	}
	return last, rows.Err()
}

func checkpointPlaySession(ctx context.Context, tx *sql.Tx, s openPlaySession, end time.Time, closeSession bool) error {
	duration := max(int64(0), int64(end.Sub(s.start)/time.Second))
	var ended any
	if closeSession {
		ended = s.start.Add(time.Duration(duration) * time.Second).UTC().Format(time.RFC3339)
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE play_sessions SET ended_at = ?, duration_secs = ?
		WHERE id = ? AND ended_at IS NULL`, ended, duration, s.id)
	return err
}

func startObservedSession(ctx context.Context, tx *sql.Tx, serverID int, o sessionObservation, now time.Time) error {
	start := now
	if !o.loginAt.Before(now.Add(-sessionMaxObservationGap)) && !o.loginAt.After(now) {
		start = o.loginAt
	}
	// A delayed or stale login hint must never overlap a prior closed interval,
	// including one checkpointed during a graceful dashboard shutdown.
	var lastEnd sql.NullString
	if err := tx.QueryRowContext(ctx, `
		SELECT MAX(ended_at) FROM play_sessions
		WHERE server_id = ? AND account_id = ? AND ended_at IS NOT NULL`,
		serverID, o.accountID).Scan(&lastEnd); err != nil {
		return err
	}
	if lastEnd.Valid {
		at, err := time.Parse(time.RFC3339, lastEnd.String)
		if err != nil {
			return err
		}
		if start.Before(at) {
			start = now
		}
		if now.Before(at) {
			// Wall clock moved backwards. Do not create overlapping intervals.
			return nil
		}
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO play_sessions(server_id, account_id, started_at, duration_secs)
		VALUES(?, ?, ?, ?)`, serverID, o.accountID, start.UTC().Format(time.RFC3339), int64(now.Sub(start)/time.Second))
	return err
}

// Reconcile an entire successful snapshot atomically. An unsuccessful poll
// never calls this function. If observations are too far apart, close at the
// last confirmed time and start a new observed span rather than crediting the
// missing interval. The tracker is a single writer per server.
func recordSessionObservations(ctx context.Context, observations []sessionObservation, db *sql.DB, serverID int, now time.Time) error {
	now = now.UTC().Truncate(time.Second)
	byAccount := make(map[int64]sessionObservation, len(observations))
	for _, o := range observations {
		if old, ok := byAccount[o.accountID]; !ok || o.loginAt.After(old.loginAt) {
			byAccount[o.accountID] = o
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Acquire the SQLite write reservation before reading checkpoints, so a
	// concurrent snapshot write cannot invalidate a read-to-write upgrade.
	if _, err := tx.ExecContext(ctx, "UPDATE play_sessions SET duration_secs = duration_secs WHERE 0"); err != nil {
		return err
	}
	open, err := loadOpenPlaySessions(ctx, tx, serverID)
	if err != nil {
		return err
	}
	seen := make(map[int64]bool, len(open))
	for _, s := range open {
		if seen[s.accountID] {
			// Legacy duplicate open rows cannot represent additional playtime.
			// Close the duplicate at its start; keep the historical row.
			if err := checkpointPlaySession(ctx, tx, s, s.start, true); err != nil {
				return err
			}
			continue
		}
		seen[s.accountID] = true
		if s.legacy {
			s.last, err = legacySessionCheckpoint(ctx, tx, serverID, s, now)
			if err != nil {
				return err
			}
		}
		if now.Before(s.last) {
			// A wall-clock correction must not shrink an existing checkpoint.
			delete(byAccount, s.accountID)
			continue
		}
		o, present := byAccount[s.accountID]
		recent := now.Sub(s.last) <= sessionMaxObservationGap
		relogged := present && o.loginAt.After(s.last) && !o.loginAt.After(now)
		if present && o.online && recent && !relogged {
			if err := checkpointPlaySession(ctx, tx, s, now, false); err != nil {
				return err
			}
			delete(byAccount, s.accountID)
			continue
		}
		end := s.last
		// Only use the native disconnect when it agrees with the last
		// observation and the time of a subsequently observed login, if any.
		if recent && present && o.disconnectAt.After(end) && !o.disconnectAt.After(now) &&
			(!relogged || !o.disconnectAt.After(o.loginAt)) {
			end = o.disconnectAt
		}
		if err := checkpointPlaySession(ctx, tx, s, end, true); err != nil {
			return err
		}
	}
	for _, o := range byAccount {
		if o.online {
			if err := startObservedSession(ctx, tx, serverID, o, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
