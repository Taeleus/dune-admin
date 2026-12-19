package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Sweep half-open intervals per account. Each elementary segment is
// assigned once, in priority order: measured, already applied, candidate.
// Group equal endpoints before taking running totals to handle ties.
const recoveryCTE = `
WITH
sessions AS (
 SELECT account_id AS id, unixepoch(started_at) AS start, coalesce(duration_secs,0) AS dur
 FROM play_sessions WHERE server_id=?1
),
samples AS (
 SELECT DISTINCT account_id AS id, unixepoch(snapped_at) AS stamp
 FROM stat_snapshots WHERE server_id=?1 AND unixepoch(snapped_at) BETWEEN ?2-330 AND ?3
),
pairs AS (
 SELECT id, lag(stamp) OVER (PARTITION BY id ORDER BY stamp) AS prev, stamp FROM samples
),
spans(id,lo,hi,m,r,s) AS (
 SELECT id,max(start,?2),min(start+dur,?3),1,0,0
 FROM sessions WHERE dur>0 AND start<?3 AND start+dur>?2
 UNION ALL
 SELECT p.account_id,max(p.lo,?2),min(p.hi,?3),0,1,0
 FROM playtime_credits p JOIN playtime_recoveries b ON b.id=p.batch_id
 WHERE b.server_id=?1 AND b.undone_at IS NULL AND p.lo<?3 AND p.hi>?2
 UNION ALL
 SELECT id,max(prev,?2),stamp,0,0,1 FROM pairs
 WHERE stamp>?2 AND stamp-prev BETWEEN 1 AND 330
),
events AS (
 SELECT id,lo AS at,m,r,s FROM spans
 UNION ALL SELECT id,hi,-m,-r,-s FROM spans
),
pieces AS (
 SELECT id,at AS lo,lead(at) OVER w AS hi,
        sum(sum(m)) OVER w AS measured,sum(sum(r)) OVER w AS applied,
        sum(sum(s)) OVER w AS inferred
 FROM events GROUP BY id,at WINDOW w AS (PARTITION BY id ORDER BY at)
),
gaps AS (
 SELECT id,lo,hi FROM pieces WHERE measured=0 AND applied=0 AND inferred>0 AND hi>lo
)`

// Collapse adjacent snapshot pairs, keeping real gaps and measured spans.
const recoverySelect = `,
marked AS (
 SELECT *, CASE WHEN lag(hi) OVER (PARTITION BY id ORDER BY lo)=lo THEN 0 ELSE 1 END AS boundary
 FROM gaps
),
runs AS (
 SELECT *,sum(boundary) OVER (PARTITION BY id ORDER BY lo) AS grp FROM marked
)
SELECT id,min(lo),max(hi) FROM runs GROUP BY id,grp ORDER BY id,min(lo)`

type recoverySpan struct {
	AccountID int64 `json:"account_id,string"`
	Lo        int64 `json:"start_unix"`
	Hi        int64 `json:"end_unix"`
}

type playtimeReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func recoveryPreview(ctx context.Context, db playtimeReader, server int, from, until int64) ([]recoverySpan, error) {
	rows, err := db.QueryContext(ctx, recoveryCTE+recoverySelect, server, from, until)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]recoverySpan, 0)
	for rows.Next() {
		var s recoverySpan
		if err := rows.Scan(&s.AccountID, &s.Lo, &s.Hi); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func recoveryDigest(server int, from, until int64, spans []recoverySpan) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("v1/%d/%d/%d/%v", server, from, until, spans))))
}

var errRecoveryChanged = errors.New("recovery changed, refresh the report")

func applyRecovery(ctx context.Context, db *sql.DB, server int, from, until int64, digest string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Reserve the write before revalidating the exact intervals reviewed.
	res, err := tx.ExecContext(ctx, `INSERT INTO playtime_recoveries
		(server_id,from_ts,until_ts,applied_at,digest) VALUES(?,?,?,unixepoch(),?)`, server, from, until, digest)
	if err != nil {
		return err
	}
	batch, err := res.LastInsertId()
	if err != nil {
		return err
	}
	spans, err := recoveryPreview(ctx, tx, server, from, until)
	if err != nil {
		return err
	}
	if len(spans) == 0 || recoveryDigest(server, from, until, spans) != digest {
		return errRecoveryChanged
	}
	for _, s := range spans {
		if _, err := tx.ExecContext(ctx, `INSERT INTO playtime_credits(batch_id,account_id,lo,hi)
			VALUES(?,?,?,?)`, batch, s.AccountID, s.Lo, s.Hi); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func undoRecovery(ctx context.Context, db *sql.DB, server int, batch int64) error {
	res, err := db.ExecContext(ctx, `UPDATE playtime_recoveries SET undone_at=unixepoch()
		WHERE id=? AND server_id=? AND undone_at IS NULL`, batch, server)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errRecoveryChanged
	}
	return nil
}

func canManageRecovery(r *http.Request) bool {
	if !authEnabled(loadedConfig) {
		return true
	}
	claims, err := sessionFromRequest(r)
	return err == nil && (claims.Owner || capsForSession(claims)[capConfigWrite])
}

func handlePlaytimeRecovery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !canManageRecovery(r) {
		jsonErr(w, errors.New("configuration write access required"), http.StatusForbidden)
		return
	}
	if globalSessionDB == nil || dbFromCtx(r) == nil {
		jsonErr(w, errors.New("database unavailable"), http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Action string `json:"action"`
		From   int64  `json:"from"`
		Until  int64  `json:"until"`
		Digest string `json:"digest"`
		Batch  int64  `json:"batch"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req); err != nil {
		jsonErr(w, errors.New("invalid recovery request"), http.StatusBadRequest)
		return
	}
	server := storeScopeFromCtx(r)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	now := time.Now().Unix()
	var err error
	switch {
	case req.Action == "undo" && req.Batch > 0:
		err = undoRecovery(ctx, globalSessionDB, server, req.Batch)
	case req.Action == "apply" && req.Until <= now-60 && req.Until >= now-960 &&
		req.From > 0 && req.From < req.Until && req.Until-req.From <= 90*86400 && len(req.Digest) == 64:
		err = applyRecovery(ctx, globalSessionDB, server, req.From, req.Until, req.Digest)
	default:
		jsonErr(w, errors.New("invalid or expired preview, refresh the report"), http.StatusBadRequest)
		return
	}
	if errors.Is(err, errRecoveryChanged) {
		jsonErr(w, err, http.StatusConflict)
		return
	}
	if err != nil {
		componentLog("sessions").Error().Err(err).Msg("playtime recovery failed")
		jsonErr(w, errors.New("playtime recovery failed"), http.StatusInternalServerError)
		return
	}
	jsonOK(w, map[string]bool{"ok": true})
}

type recoveryBatch struct {
	ID        int64          `json:"id"`
	AppliedAt int64          `json:"applied_at"`
	UndoneAt  int64          `json:"undone_at"`
	Intervals []recoverySpan `json:"intervals"`
}

func recoveryHistory(ctx context.Context, tx *sql.Tx, server int) ([]recoveryBatch, error) {
	rows, err := tx.QueryContext(ctx, `SELECT b.id,b.applied_at,coalesce(b.undone_at,0),p.account_id,p.lo,p.hi
		FROM playtime_recoveries b JOIN playtime_credits p ON p.batch_id=b.id
		WHERE b.server_id=? ORDER BY b.id DESC,p.account_id,p.lo`, server)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]recoveryBatch, 0)
	for rows.Next() {
		var b recoveryBatch
		var s recoverySpan
		if err := rows.Scan(&b.ID, &b.AppliedAt, &b.UndoneAt, &s.AccountID, &s.Lo, &s.Hi); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != b.ID {
			out = append(out, b)
		}
		last := &out[len(out)-1]
		last.Intervals = append(last.Intervals, s)
	}
	return out, rows.Err()
}
