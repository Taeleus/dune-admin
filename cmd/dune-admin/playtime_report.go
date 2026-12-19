package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// One read statement gives both sources a consistent SQLite snapshot.
// Clip to [from, until), allowing a sample just before the window to
// anchor the first interval. Deduplicate recorded spans and their union
// with snapshot spans independently using the furthest prior endpoint.
const playtimeReportSQL = `
WITH
sessions AS (
 SELECT account_id AS id, unixepoch(started_at) AS start, coalesce(duration_secs,0) AS dur
 FROM play_sessions WHERE server_id=?1
),
recorded AS (
 SELECT id, max(start,?2) AS lo, min(start+dur,?3) AS hi
 FROM sessions WHERE dur>0 AND start<?3 AND start+dur>?2
),
samples AS (
 SELECT DISTINCT account_id AS id, unixepoch(snapped_at) AS stamp
 FROM stat_snapshots WHERE server_id=?1 AND unixepoch(snapped_at) BETWEEN ?2-330 AND ?3
),
pairs AS (
 SELECT id, lag(stamp) OVER (PARTITION BY id ORDER BY stamp) AS prev, stamp
 FROM samples
),
spans AS (
 SELECT id, lo, hi, 0 AS kind FROM recorded
 UNION ALL SELECT id, lo, hi, 1 FROM recorded
 UNION ALL SELECT id, max(prev,?2), stamp, 1 FROM pairs
 WHERE stamp>?2 AND stamp-prev BETWEEN 1 AND 330
),
ordered AS (
 SELECT *, max(hi) OVER (PARTITION BY id,kind ORDER BY lo,hi
    ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS prior
 FROM spans
),
coverage AS (
 SELECT id, kind, sum(max(0,hi-max(lo,coalesce(prior,lo)))) AS seconds,
        sum(hi-lo) AS raw
 FROM ordered GROUP BY id,kind
),
counts AS (
 SELECT id, count(*) AS zeros, 0 AS points FROM sessions
 WHERE dur=0 AND start>=?2 AND start<?3 GROUP BY id
 UNION ALL SELECT id,0,count(*) FROM samples WHERE stamp>=?2 GROUP BY id
 UNION ALL SELECT id,0,0 FROM coverage WHERE kind=0
),
accounts AS (
 SELECT id,sum(zeros) AS zeros,sum(points) AS points FROM counts GROUP BY id
)
SELECT a.id, coalesce(r.seconds,0), coalesce(u.seconds,0)-coalesce(r.seconds,0),
       coalesce(r.raw-r.seconds,0), a.zeros, a.points
FROM accounts a
LEFT JOIN coverage r ON r.id=a.id AND r.kind=0
LEFT JOIN coverage u ON u.id=a.id AND u.kind=1
ORDER BY a.id`

type playtimeRow struct {
	AccountID int64  `json:"account_id,string"`
	Name      string `json:"name"`
	Recorded  int64  `json:"recorded_secs"`
	Estimated int64  `json:"estimated_secs"`
	Overlap   int64  `json:"overlap_secs"`
	ZeroRows  int64  `json:"zero_rows"`
	Samples   int64  `json:"samples"`
}

func readPlaytimeReport(ctx context.Context, db *sql.DB, serverID int, from, until int64) ([]playtimeRow, error) {
	rows, err := db.QueryContext(ctx, playtimeReportSQL, serverID, from, until)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]playtimeRow, 0)
	for rows.Next() {
		var p playtimeRow
		if err := rows.Scan(&p.AccountID, &p.Recorded, &p.Estimated, &p.Overlap, &p.ZeroRows, &p.Samples); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func handlePlaytimeReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	days, ok := map[string]int{"": 7, "7": 7, "30": 30, "90": 90}[r.URL.Query().Get("days")]
	if !ok {
		jsonErr(w, errors.New("days must be 7, 30 or 90"), http.StatusBadRequest)
		return
	}
	if globalSessionDB == nil || dbFromCtx(r) == nil {
		jsonErr(w, errors.New("player or session database unavailable"), http.StatusServiceUnavailable)
		return
	}
	players, err := cachedPlayers(r)
	if err != nil {
		jsonErr(w, errors.New("cannot load player names"), http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	until := time.Now().UTC().Truncate(time.Second)
	from := until.AddDate(0, 0, -days)
	rows, err := readPlaytimeReport(ctx, globalSessionDB, storeScopeFromCtx(r), from.Unix(), until.Unix())
	if err != nil {
		componentLog("sessions").Error().Err(err).Msg("read playtime report failed")
		jsonErr(w, errors.New("cannot read playtime report"), http.StatusInternalServerError)
		return
	}
	names := make(map[int64]string, len(players))
	for _, p := range players {
		names[p.AccountID] = p.Name
	}
	for i := range rows {
		rows[i].Name = names[rows[i].AccountID]
		delete(names, rows[i].AccountID)
	}
	for id, name := range names {
		rows = append(rows, playtimeRow{AccountID: id, Name: name})
	}
	jsonOK(w, map[string]any{"from": from, "until": until, "players": rows})
}
