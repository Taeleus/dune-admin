package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"
)

const reportSelect = `,
totals AS (
 SELECT id,
   sum(CASE WHEN measured>0 THEN hi-lo ELSE 0 END) AS recorded,
   sum(CASE WHEN measured=0 AND applied>0 THEN hi-lo ELSE 0 END) AS recovered,
   sum(CASE WHEN measured=0 AND applied=0 AND inferred>0 THEN hi-lo ELSE 0 END) AS extra,
   sum(max(measured-1,0)*(hi-lo)) AS overlap
 FROM pieces WHERE hi>lo GROUP BY id
),
counts AS (
 SELECT id,count(*) AS zeros,0 AS points FROM sessions
 WHERE dur=0 AND start>=?2 AND start<?3 GROUP BY id
 UNION ALL SELECT id,0,count(*) FROM samples WHERE stamp>=?2 GROUP BY id
 UNION ALL SELECT id,0,0 FROM totals
),
accounts AS (
 SELECT id,sum(zeros) AS zeros,sum(points) AS points FROM counts GROUP BY id
)
SELECT a.id,coalesce(t.recorded,0),coalesce(t.extra,0),coalesce(t.overlap,0),
       a.zeros,a.points,coalesce(t.recovered,0)
FROM accounts a LEFT JOIN totals t ON t.id=a.id ORDER BY a.id`

type playtimeRow struct {
	AccountID int64  `json:"account_id,string"`
	Name      string `json:"name"`
	Recorded  int64  `json:"recorded_secs"`
	Recovered int64  `json:"recovered_secs"`
	Estimated int64  `json:"estimated_secs"`
	Overlap   int64  `json:"overlap_secs"`
	ZeroRows  int64  `json:"zero_rows"`
	Samples   int64  `json:"samples"`
}

func readPlaytimeReport(ctx context.Context, db playtimeReader, serverID int, from, until int64) ([]playtimeRow, error) {
	rows, err := db.QueryContext(ctx, recoveryCTE+reportSelect, serverID, from, until)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]playtimeRow, 0)
	for rows.Next() {
		var p playtimeRow
		if err := rows.Scan(&p.AccountID, &p.Recorded, &p.Estimated, &p.Overlap, &p.ZeroRows, &p.Samples, &p.Recovered); err != nil {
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
	// Leave the last minute to settle, beyond the tracker's 25-second
	// login hint and checkpoint window.
	until := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	from := until.AddDate(0, 0, -days)
	server := storeScopeFromCtx(r)
	tx, err := globalSessionDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		jsonErr(w, errors.New("report unavailable"), http.StatusServiceUnavailable)
		return
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := readPlaytimeReport(ctx, tx, server, from.Unix(), until.Unix())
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
	spans, err := recoveryPreview(ctx, tx, server, from.Unix(), until.Unix())
	if err != nil {
		jsonErr(w, errors.New("cannot preview recovery"), http.StatusInternalServerError)
		return
	}
	batches, err := recoveryHistory(ctx, tx, server)
	if err != nil {
		jsonErr(w, errors.New("cannot load recovery history"), http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(); err != nil {
		jsonErr(w, errors.New("cannot finish report"), http.StatusInternalServerError)
		return
	}
	jsonOK(w, map[string]any{
		"from": from, "until": until, "players": rows, "batches": batches,
		"can_manage": canManageRecovery(r), "intervals": spans,
		"digest": recoveryDigest(server, from.Unix(), until.Unix(), spans),
	})
}
