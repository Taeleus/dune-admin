package main

import (
	"context"
	"errors"
	"testing"
)

func TestRecoverPlaytimeAndUndo(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	ctx := context.Background()
	_, err := db.Exec(`
		INSERT INTO play_sessions(server_id,account_id,started_at,ended_at,duration_secs) VALUES
		(1,22,'1970-01-01T00:20:00Z','1970-01-01T00:22:00Z',120),
		(1,22,'1970-01-01T00:16:40Z','1970-01-01T00:16:40Z',0);
		INSERT INTO stat_snapshots(server_id,account_id,snapped_at) VALUES
		(1,22,datetime(1000,'unixepoch')),(1,22,datetime(1300,'unixepoch')),
		(1,22,datetime(1600,'unixepoch')),(1,22,datetime(1600,'unixepoch')),
		(1,22,datetime(2000,'unixepoch')),(1,22,datetime(2330,'unixepoch')),
		(2,22,datetime(1000,'unixepoch')),(2,22,datetime(1300,'unixepoch'));`)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := recoveryPreview(ctx, db, 1, 900, 2400)
	if err != nil || len(preview) != 3 {
		t.Fatalf("preview %+v: %v", preview, err)
	}
	key := recoveryDigest(1, 900, 2400, preview)
	if err := applyRecovery(ctx, db, 2, 900, 2400, key); !errors.Is(err, errRecoveryChanged) {
		t.Fatalf("wrong server: %v", err)
	}
	if err := applyRecovery(ctx, db, 1, 900, 2400, key); err != nil {
		t.Fatal(err)
	}
	if err := applyRecovery(ctx, db, 1, 900, 2400, key); !errors.Is(err, errRecoveryChanged) {
		t.Fatalf("replay: %v", err)
	}
	checkObservedStats(t, db, 22, 930, 2, 465)
	total, err := getServerPlaytimeSecs(ctx, db, 1)
	if err != nil || total != 930 {
		t.Fatalf("total %d: %v", total, err)
	}
	rows, err := readPlaytimeReport(ctx, db, 1, 900, 2400)
	if err != nil || len(rows) != 1 || rows[0].Recovered != 810 || rows[0].Estimated != 0 || rows[0].Recorded != 120 {
		t.Fatalf("report %+v: %v", rows, err)
	}
	if _, err := db.Exec("DELETE FROM stat_snapshots"); err != nil {
		t.Fatal(err)
	}
	history, err := getSessionHistory(ctx, db, 1, 22, 200)
	if err != nil || len(history) != 5 {
		t.Fatalf("history %+v: %v", history, err)
	}
	var recovered int64
	for _, s := range history {
		if s.Recovered {
			recovered += s.DurationSecs
		}
	}
	if recovered != 810 {
		t.Fatalf("estimated seconds: %d", recovered)
	}
	if err := undoRecovery(ctx, db, 2, 1); !errors.Is(err, errRecoveryChanged) {
		t.Fatalf("wrong server undo: %v", err)
	}
	if err := undoRecovery(ctx, db, 1, 1); err != nil {
		t.Fatal(err)
	}
	checkObservedStats(t, db, 22, 120, 1, 120)
	if err := undoRecovery(ctx, db, 1, 1); !errors.Is(err, errRecoveryChanged) {
		t.Fatalf("undo replay: %v", err)
	}
	var originals, audit int
	if err := db.QueryRow("SELECT count(*) FROM play_sessions").Scan(&originals); err != nil || originals != 2 {
		t.Fatalf("originals %d: %v", originals, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM playtime_recoveries WHERE undone_at IS NOT NULL").Scan(&audit); err != nil || audit != 1 {
		t.Fatalf("audit %d: %v", audit, err)
	}
}

func TestSessionStatsReconstructRuns(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	ctx := context.Background()
	_, err := db.Exec(`
		INSERT INTO play_sessions(server_id,account_id,started_at,duration_secs) VALUES
		(1,22,datetime(1000,'unixepoch'),100),(1,22,datetime(1200,'unixepoch'),100),
		(1,22,datetime(1301,'unixepoch'),30),(1,22,datetime(1300,'unixepoch'),0),
		(1,23,datetime(1000,'unixepoch'),100),(1,23,datetime(1010,'unixepoch'),10),
		(1,23,datetime(1090,'unixepoch'),20);
		INSERT INTO playtime_recoveries(server_id,from_ts,until_ts,applied_at,digest) VALUES
		(1,900,1500,1600,'first'),(1,900,1500,1700,'second'),(2,900,1500,1800,'other');
		INSERT INTO playtime_credits(batch_id,account_id,lo,hi) VALUES
		(1,22,1100,1150),(2,22,1150,1200),(3,22,1300,1301),(1,24,900,960);`)
	if err != nil {
		t.Fatal(err)
	}
	// Two credits bridge a gap. A one-second gap on this server remains.
	checkObservedStats(t, db, 22, 330, 2, 165)
	// Nested observations preserve the original total but cover 110 seconds.
	checkObservedStats(t, db, 23, 130, 1, 110)
	checkObservedStats(t, db, 24, 60, 1, 60)
	if err := undoRecovery(ctx, db, 1, 1); err != nil {
		t.Fatal(err)
	}
	checkObservedStats(t, db, 22, 280, 3, 93)
	checkObservedStats(t, db, 24, 0, 0, 0)
}
