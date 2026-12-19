package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "modernc.org/sqlite"
)

var globalSessionDB *sql.DB

type sessionStats struct {
	TotalPlaytimeSecs int64 `json:"total_playtime_secs"`
	RecoveredSecs     int64 `json:"recovered_secs"`
	SessionCount      int64 `json:"session_count"`
	AvgSessionSecs    int64 `json:"avg_session_secs"`
}

func resolveSessionDBPath() string {
	if p := os.Getenv("DUNE_ADMIN_SESSIONS_DB"); p != "" {
		return p
	}
	return filepath.Join(configDir(), "sessions.db")
}

func openSessionDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open session db: %w", err)
	}
	if err := initSessionSchema(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init session schema: %w", err)
	}
	return db, nil
}

func initSessionSchema(db *sql.DB) error {
	// play_sessions / stat_snapshots are server-scoped via an integer FK →
	// servers(id) ON DELETE CASCADE.
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS play_sessions (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			server_id     INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
			account_id    INTEGER NOT NULL,
			started_at    TEXT    NOT NULL,
			ended_at      TEXT,
			duration_secs INTEGER
		);
		CREATE TABLE IF NOT EXISTS playtime_recoveries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
			from_ts INTEGER NOT NULL, until_ts INTEGER NOT NULL,
			applied_at INTEGER NOT NULL, undone_at INTEGER, digest TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS playtime_credits (
			batch_id INTEGER NOT NULL REFERENCES playtime_recoveries(id) ON DELETE CASCADE,
			account_id INTEGER NOT NULL, lo INTEGER NOT NULL, hi INTEGER NOT NULL CHECK(hi>lo),
			PRIMARY KEY(batch_id,account_id,lo)
		);
		CREATE INDEX IF NOT EXISTS idx_ps_account ON play_sessions(account_id);
		CREATE TABLE IF NOT EXISTS stat_snapshots (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			server_id       INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
			account_id      INTEGER NOT NULL,
			snapped_at      TEXT    NOT NULL,
			char_xp         INTEGER,
			skill_points    INTEGER,
			intel_points    INTEGER,
			combat_xp       INTEGER,
			crafting_xp     INTEGER,
			gathering_xp    INTEGER,
			exploration_xp  INTEGER,
			sabotage_xp     INTEGER,
			solaris_balance INTEGER
		);
		CREATE INDEX IF NOT EXISTS idx_ss_account ON stat_snapshots(account_id, snapped_at);
	`); err != nil {
		return err
	}
	return nil
}

// closeOrphanedSessions seals open observations at their durable checkpoint,
// never at the shutdown wall clock. Legacy rows without one retain zero.
func closeOrphanedSessions(db *sql.DB, serverID int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := db.ExecContext(ctx, `
		UPDATE play_sessions
		SET ended_at = COALESCE(strftime('%Y-%m-%dT%H:%M:%SZ', started_at,
			printf('+%d seconds', MAX(COALESCE(duration_secs, 0), 0))), started_at),
		    duration_secs = MAX(COALESCE(duration_secs, 0), 0)
		WHERE server_id = ? AND ended_at IS NULL
	`, serverID)
	return err
}

// recordSessions is the observation-only entry point (no native timestamps).
func recordSessions(ctx context.Context, onlineIDs []int64, db *sql.DB, serverID int) error {
	observations := make([]sessionObservation, 0, len(onlineIDs))
	for _, id := range onlineIDs {
		observations = append(observations, sessionObservation{accountID: id, online: true})
	}
	return recordSessionObservations(ctx, observations, db, serverID, time.Now())
}

// Count continuous runs across checkpoints and applied recovery credits.
// Compare with the furthest prior end, since a nested span can end earlier.
// Keep lifetime accounting unchanged, but count overlapping seconds only
// once in the average. An unparseable legacy start stays a separate row.
func getSessionStats(ctx context.Context, db *sql.DB, serverID int, accountID int64) (sessionStats, error) {
	row := db.QueryRowContext(ctx, `
		WITH spans(lo, dur, credit) AS (
			SELECT unixepoch(started_at), duration_secs, 0
			FROM play_sessions
			WHERE server_id=?1 AND account_id=?2 AND duration_secs>0
			UNION ALL
			SELECT p.lo, p.hi-p.lo, p.hi-p.lo
			FROM playtime_credits p JOIN playtime_recoveries b ON b.id=p.batch_id
			WHERE b.server_id=?1 AND p.account_id=?2 AND b.undone_at IS NULL
		), ordered AS (
			SELECT *, max(lo+dur) OVER (
				ORDER BY lo, dur DESC ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING
			) AS prior_end
			FROM spans
		)
		SELECT coalesce(sum(dur),0), coalesce(sum(credit),0),
			count(CASE WHEN prior_end IS NULL OR lo>prior_end THEN 1 END),
			coalesce(sum(CASE WHEN prior_end IS NULL OR lo>=prior_end THEN dur
				ELSE max(0,lo+dur-prior_end) END),0)
		FROM ordered
	`, serverID, accountID)

	var stats sessionStats
	var covered int64
	if err := row.Scan(&stats.TotalPlaytimeSecs, &stats.RecoveredSecs, &stats.SessionCount, &covered); err != nil {
		return sessionStats{}, fmt.Errorf("get session stats: %w", err)
	}
	if stats.SessionCount > 0 {
		stats.AvgSessionSecs = covered / stats.SessionCount
	}
	return stats, nil
}

// startSessionTracking opens the session DB and starts the poller. Returns a
// cancel func that stops the poller. Errors are logged, not fatal.
func startSessionTracking() context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	if err := initSessionPoller(ctx, &wg); err != nil {
		componentLog("sessions").Warn().Err(err).Msg("session tracker init failed")
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

// initSessionPoller initialises the session database and starts one background
// polling goroutine per registered server. When globalStore is available the
// unified handle is used directly; otherwise a dedicated file is opened (legacy
// / test mode). Skips gracefully when no servers have a DB connection.
func initSessionPoller(ctx context.Context, wg *sync.WaitGroup) error {
	var sdb *sql.DB
	if globalStore != nil {
		sdb = globalStore
	} else {
		var err error
		sdb, err = openSessionDB(resolveSessionDBPath())
		if err != nil {
			return fmt.Errorf("open session db: %w", err)
		}
	}
	globalSessionDB = sdb

	servers := globalRegistry.All()
	started := 0
	for _, sc := range servers {
		if sc.DB == nil {
			serverLog("sessions", sc).Info().Msg("session poller: DB not connected, skipping")
			continue
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			startSessionPoller(ctx, sc.DB, sdb, sc.StoreScope, sessionObservationInterval)
		}()
		go func() {
			defer wg.Done()
			startSnapshotPoller(ctx, sc.DB, sdb, sc.StoreScope)
		}()
		started++
	}
	if started == 0 {
		componentLog("sessions").Info().Msg("session poller: no servers with DB connections, skipping poll loop")
	}
	return nil
}

type sessionRecord struct {
	StartedAt    string `json:"started_at"`
	EndedAt      string `json:"ended_at"`
	DurationSecs int64  `json:"duration_secs"`
	Active       bool   `json:"active,omitempty"`
	Recovered    bool   `json:"recovered,omitempty"`
}

func getSessionHistory(ctx context.Context, db *sql.DB, serverID int, accountID int64, limit int) ([]sessionRecord, error) {
	// Newest window, returned ascending for the charts (#294): the inner DESC
	// LIMIT keeps the cap on the most recent rows — a plain ASC LIMIT would
	// permanently return the oldest rows once the account exceeds the cap.
	rows, err := db.QueryContext(ctx, `
		SELECT started_at, ended_at, duration_secs, recovered FROM (
			SELECT started_at, ended_at, COALESCE(duration_secs, 0) AS duration_secs, 0 AS recovered
			FROM play_sessions
			WHERE server_id = ?1 AND account_id = ?2 AND (ended_at IS NOT NULL OR duration_secs IS NOT NULL)
			UNION ALL
			SELECT strftime('%Y-%m-%dT%H:%M:%SZ',p.lo,'unixepoch'),
			       strftime('%Y-%m-%dT%H:%M:%SZ',p.hi,'unixepoch'), p.hi-p.lo, 1
			FROM playtime_credits p JOIN playtime_recoveries b ON b.id=p.batch_id
			WHERE b.server_id=?1 AND p.account_id=?2 AND b.undone_at IS NULL
			ORDER BY started_at DESC
			LIMIT ?3
		) ORDER BY started_at ASC
	`, serverID, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("query session history for account %d: %w", accountID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []sessionRecord
	for rows.Next() {
		var r sessionRecord
		var end sql.NullString
		if err := rows.Scan(&r.StartedAt, &end, &r.DurationSecs, &r.Recovered); err != nil {
			return nil, fmt.Errorf("scan session record: %w", err)
		}
		r.EndedAt = end.String
		if !end.Valid {
			// For active spans the end field is the last confirmed observation.
			// Mark them explicitly so consumers do not mistake this for logout.
			start, err := time.Parse(time.RFC3339, r.StartedAt)
			if err != nil {
				return nil, fmt.Errorf("parse active session start: %w", err)
			}
			r.EndedAt = start.Add(time.Duration(r.DurationSecs) * time.Second).UTC().Format(time.RFC3339)
			r.Active = true
		}
		out = append(out, r)
	}
	if out == nil {
		out = []sessionRecord{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate session history for account %d: %w", accountID, err)
	}
	return out, nil
}

type statSnapshot struct {
	AccountID      int64  `json:"account_id"`
	SnappedAt      string `json:"snapped_at"`
	CharXP         *int64 `json:"char_xp"`
	SkillPoints    *int   `json:"skill_points"`
	IntelPoints    *int   `json:"intel_points"`
	CombatXP       *int   `json:"combat_xp"`
	CraftingXP     *int   `json:"crafting_xp"`
	GatheringXP    *int   `json:"gathering_xp"`
	ExplorationXP  *int   `json:"exploration_xp"`
	SabotageXP     *int   `json:"sabotage_xp"`
	SolarisBalance *int64 `json:"solaris_balance"`
}

func writeStatSnapshot(ctx context.Context, sdb *sql.DB, snap statSnapshot, serverID int) error {
	_, err := sdb.ExecContext(ctx, `
		INSERT INTO stat_snapshots(
			server_id, account_id, snapped_at,
			char_xp, skill_points, intel_points,
			combat_xp, crafting_xp, gathering_xp, exploration_xp, sabotage_xp,
			solaris_balance
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		serverID, snap.AccountID, snap.SnappedAt,
		snap.CharXP, snap.SkillPoints, snap.IntelPoints,
		snap.CombatXP, snap.CraftingXP, snap.GatheringXP, snap.ExplorationXP, snap.SabotageXP,
		snap.SolarisBalance,
	)
	if err != nil {
		return fmt.Errorf("write stat snapshot for account %d: %w", snap.AccountID, err)
	}
	return nil
}

func getStatSnapshotHistory(ctx context.Context, sdb *sql.DB, serverID int, accountID int64, limit int) ([]statSnapshot, error) {
	// Newest window, returned ascending for the charts (#294): snapshots accrue
	// one row per online 5-minute tick, so any fixed cap is exceeded within
	// days — the inner DESC LIMIT keeps the cap on the most recent rows.
	rows, err := sdb.QueryContext(ctx, `
		SELECT snapped_at, char_xp, skill_points, intel_points,
		       combat_xp, crafting_xp, gathering_xp, exploration_xp, sabotage_xp,
		       solaris_balance
		FROM (
			SELECT snapped_at, char_xp, skill_points, intel_points,
			       combat_xp, crafting_xp, gathering_xp, exploration_xp, sabotage_xp,
			       solaris_balance
			FROM stat_snapshots
			WHERE server_id = ? AND account_id = ?
			ORDER BY snapped_at DESC
			LIMIT ?
		) ORDER BY snapped_at ASC
	`, serverID, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("query stat snapshot history for account %d: %w", accountID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []statSnapshot
	for rows.Next() {
		s := statSnapshot{AccountID: accountID}
		if err := rows.Scan(&s.SnappedAt, &s.CharXP, &s.SkillPoints, &s.IntelPoints,
			&s.CombatXP, &s.CraftingXP, &s.GatheringXP, &s.ExplorationXP, &s.SabotageXP,
			&s.SolarisBalance,
		); err != nil {
			return nil, fmt.Errorf("scan stat snapshot: %w", err)
		}
		out = append(out, s)
	}
	if out == nil {
		out = []statSnapshot{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stat snapshots for account %d: %w", accountID, err)
	}
	return out, nil
}

// daySnap is one account's latest stat snapshot on a given UTC day, used by the
// faction-growth trend (#130 ext). Solaris/XP default to 0 when NULL.
type daySnap struct {
	AccountID int64
	Day       string
	Solaris   int64
	CharXP    int64
}

// getDailySnapshots returns the latest snapshot per (account, local day) within
// the last `days` days. The local timezone is resolved from the server's restart
// schedule (falls back to host-local when unset). Deduplication is done in Go
// so the local-day boundary is respected rather than the UTC day.
func getDailySnapshots(ctx context.Context, db *sql.DB, serverID int, days int) ([]daySnap, error) {
	if days < 1 {
		days = 1
	}
	loc := restartLocation(serverTimezone(serverID))
	since := time.Now().In(loc).AddDate(0, 0, -(days - 1))
	// Widen the SQL filter by 1 UTC day so snapshots near the UTC midnight
	// boundary are not excluded before Go-side tz conversion.
	sinceUTCDay := since.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	sinceLocalDay := since.In(loc).Format("2006-01-02")

	rows, err := db.QueryContext(ctx, `
		SELECT account_id, snapped_at,
		       COALESCE(solaris_balance, 0), COALESCE(char_xp, 0)
		FROM stat_snapshots
		WHERE server_id = ? AND substr(snapped_at,1,10) >= ?
		ORDER BY snapped_at DESC`, serverID, sinceUTCDay)
	if err != nil {
		return nil, fmt.Errorf("query daily snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// Deduplicate: keep the latest snapshot per (account, local day).
	type snapKey struct {
		accountID int64
		day       string
	}
	seen := make(map[snapKey]bool)
	var out []daySnap
	for rows.Next() {
		var accountID int64
		var ts string
		var solaris, xp int64
		if err := rows.Scan(&accountID, &ts, &solaris, &xp); err != nil {
			return nil, fmt.Errorf("scan daily snapshot: %w", err)
		}
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			continue
		}
		day := t.In(loc).Format("2006-01-02")
		if day < sinceLocalDay {
			continue
		}
		k := snapKey{accountID, day}
		if !seen[k] {
			seen[k] = true
			out = append(out, daySnap{AccountID: accountID, Day: day, Solaris: solaris, CharXP: xp})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate daily snapshots: %w", err)
	}
	return out, nil
}

func pollSessionState(ctx context.Context, pool *pgxpool.Pool, db *sql.DB, serverID int) {
	pollCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	observations, err := cmdFetchSessionObservations(pollCtx, pool)
	if err != nil {
		componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("session poller: fetch online players failed")
		return
	}
	if err := recordSessionObservations(pollCtx, observations, db, serverID, time.Now()); err != nil {
		componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("session poller: record sessions failed")
	}
}

func pollOnce(ctx context.Context, pool *pgxpool.Pool, db *sql.DB, serverID int) {
	observations, err := cmdFetchSessionObservations(ctx, pool)
	if err != nil {
		componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("session poller: fetch online players failed")
		return
	}
	snappedAt := time.Now().UTC().Format(time.RFC3339)
	for _, o := range observations {
		if !o.online {
			continue
		}
		accountID := o.accountID
		snap, err := cmdFetchPlayerSnapshot(ctx, pool, accountID, snappedAt)
		if err != nil {
			componentLog("sessions").Warn().Int("server_id", serverID).Int64("account_id", accountID).Err(err).Msg("session poller: snapshot failed")
			continue
		}
		if err := writeStatSnapshot(ctx, db, snap, serverID); err != nil {
			componentLog("sessions").Warn().Int("server_id", serverID).Int64("account_id", accountID).Err(err).Msg("session poller: write snapshot failed")
		}
	}
}

// statSnapshotRetention bounds stat_snapshots growth: at one row per online
// player per 5 minutes the table grows forever without it (#294). 90 days keeps
// far more than the charts' newest-N window ever shows. play_sessions (one row
// per login) is deliberately kept forever.
const statSnapshotRetention = 90 * 24 * time.Hour

// pruneStatSnapshots deletes this server's snapshots older than the cutoff.
func pruneStatSnapshots(ctx context.Context, db *sql.DB, serverID int, olderThan time.Time) (int64, error) {
	res, err := db.ExecContext(ctx,
		`DELETE FROM stat_snapshots WHERE server_id = ? AND snapped_at < ?`,
		serverID, olderThan.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, fmt.Errorf("prune stat snapshots for server %d: %w", serverID, err)
	}
	return res.RowsAffected()
}

// runSnapshotPrune applies the retention policy once, logging the outcome.
func runSnapshotPrune(ctx context.Context, db *sql.DB, serverID int) {
	pruned, err := pruneStatSnapshots(ctx, db, serverID, time.Now().Add(-statSnapshotRetention))
	if err != nil {
		componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("session poller: snapshot prune failed")
		return
	}
	if pruned > 0 {
		componentLog("sessions").Info().Int("server_id", serverID).Int64("pruned", pruned).Msg("session poller: pruned old stat snapshots")
	}
}

func startSessionPoller(ctx context.Context, pool *pgxpool.Pool, db *sql.DB, serverID int, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// Seal checkpoints on orderly shutdown before the store is closed. This
	// also protects the accumulated time if the next binary is an older build.
	defer func() {
		if err := closeOrphanedSessions(db, serverID); err != nil {
			componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("session poller: seal checkpoints failed")
		}
	}()
	pollSessionState(ctx, pool, db, serverID)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pollSessionState(ctx, pool, db, serverID)
		}
	}
}

func startSnapshotPoller(ctx context.Context, pool *pgxpool.Pool, db *sql.DB, serverID int) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	// Retention runs once at startup and then daily — cheap enough to keep off
	// the 5-minute poll path.
	runSnapshotPrune(ctx, db, serverID)
	pruneTicker := time.NewTicker(24 * time.Hour)
	defer pruneTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pollOnce(ctx, pool, db, serverID)
		case <-pruneTicker.C:
			runSnapshotPrune(ctx, db, serverID)
		}
	}
}

// activityPoint is one day's session count for the server-wide activity trend
// on the Players dashboard (#130). Day is "YYYY-MM-DD" in UTC.
type activityPoint struct {
	Day   string `json:"day"`
	Count int64  `json:"count"`
}

// getServerPlaytimeSecs sums confirmed duration, including active checkpoints.
func getServerPlaytimeSecs(ctx context.Context, db *sql.DB, serverID int) (int64, error) {
	var total int64
	row := db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(duration_secs), 0) +
		 (SELECT coalesce(sum(p.hi-p.lo),0) FROM playtime_credits p
		  JOIN playtime_recoveries b ON b.id=p.batch_id
		  WHERE b.server_id=?1 AND b.undone_at IS NULL)
		 FROM play_sessions WHERE server_id = ?1 AND duration_secs > 0`,
		serverID)
	if err := row.Scan(&total); err != nil {
		return 0, fmt.Errorf("server playtime: %w", err)
	}
	return total, nil
}

// getActivityTrendCounts returns a sparse day->session-count map bucketed by
// local date in loc. since is the earliest local-time instant to include.
// The SQL window is widened by 1 UTC day so that sessions near the UTC midnight
// boundary are not accidentally excluded before the Go-side tz conversion.
func getActivityTrendCounts(ctx context.Context, db *sql.DB, serverID int, since time.Time, loc *time.Location) (map[string]int64, error) {
	// Widen by 1 UTC day to catch sessions whose UTC date precedes since.UTC()
	// but whose local date falls on or after the local since day.
	sinceUTCDay := since.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	sinceLocalDay := since.In(loc).Format("2006-01-02")

	rows, err := db.QueryContext(ctx,
		`SELECT started_at FROM play_sessions WHERE server_id = ? AND substr(started_at,1,10) >= ?`,
		serverID, sinceUTCDay)
	if err != nil {
		return nil, fmt.Errorf("query activity trend: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int64)
	for rows.Next() {
		var ts string
		if err := rows.Scan(&ts); err != nil {
			return nil, fmt.Errorf("scan activity trend: %w", err)
		}
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			continue
		}
		day := t.In(loc).Format("2006-01-02")
		if day >= sinceLocalDay {
			counts[day]++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate activity trend: %w", err)
	}
	return counts, nil
}

// fillActivityTrend turns a sparse day->count map into a contiguous, ascending
// series of `days` points ending on today (UTC), zero-filling inactive days so
// the dashboard chart shows gaps as 0. today is a parameter (not time.Now) so
// the logic is deterministic and unit-testable.
func fillActivityTrend(days int, today time.Time, counts map[string]int64) []activityPoint {
	if days < 1 {
		days = 1
	}
	out := make([]activityPoint, 0, days)
	start := today.AddDate(0, 0, -(days - 1))
	for i := 0; i < days; i++ {
		day := start.AddDate(0, 0, i).Format("2006-01-02")
		out = append(out, activityPoint{Day: day, Count: counts[day]})
	}
	return out
}

// sessionSummaryWithLoc is the testable core of sessionSummary. now and loc are
// injected so callers can control the timezone and clock in tests.
func sessionSummaryWithLoc(ctx context.Context, db *sql.DB, serverID int, days int, now time.Time, loc *time.Location) (int64, []activityPoint) {
	if db == nil {
		return 0, fillActivityTrend(days, now, map[string]int64{})
	}
	var playtime int64
	if pt, err := getServerPlaytimeSecs(ctx, db, serverID); err != nil {
		componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("sessionSummary: playtime query failed")
	} else {
		playtime = pt
	}
	since := now.AddDate(0, 0, -(days - 1))
	counts, err := getActivityTrendCounts(ctx, db, serverID, since, loc)
	if err != nil {
		componentLog("sessions").Warn().Int("server_id", serverID).Err(err).Msg("sessionSummary: trend query failed")
		counts = map[string]int64{}
	}
	return playtime, fillActivityTrend(days, now, counts)
}

// sessionSummary returns the session-derived dashboard fields: total playtime
// and a zero-filled `days`-day activity trend bucketed by the server's restart
// schedule timezone (falls back to host-local). db may be nil — then playtime
// is 0 and the trend is all zeros. Query failures are logged, not fatal.
func sessionSummary(ctx context.Context, db *sql.DB, serverID int, days int) (int64, []activityPoint) {
	loc := restartLocation(serverTimezone(serverID))
	now := time.Now().In(loc)
	return sessionSummaryWithLoc(ctx, db, serverID, days, now, loc)
}
