package main

import (
	"context"
	"testing"
)

func TestPlaytimeReport(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	// The first two overlapping sessions cover [0,240). The active
	// checkpoint covers [480,540). Snapshot evidence covers [0,600).
	_, err := db.Exec(`
		INSERT INTO play_sessions(server_id,account_id,started_at,duration_secs,ended_at) VALUES
		(1,22,datetime(900,'unixepoch'),280,datetime(1180,'unixepoch')),
		(1,22,datetime(1120,'unixepoch'),120,datetime(1240,'unixepoch')),
		(1,22,datetime(1480,'unixepoch'),60,NULL),
		(1,22,datetime(1600,'unixepoch'),0,datetime(1600,'unixepoch')),
		(1,7,datetime(1900,'unixepoch'),300,NULL),
		(2,22,datetime(1000,'unixepoch'),1000,NULL);
		INSERT INTO stat_snapshots(server_id,account_id,snapped_at) VALUES
		(1,22,datetime(1000,'unixepoch')),(1,22,datetime(1300,'unixepoch')),
		(1,22,datetime(1300,'unixepoch')),(1,22,datetime(1600,'unixepoch')),
		(1,22,datetime(1999,'unixepoch')),(1,7,datetime(1700,'unixepoch')),
		(1,33,datetime(950,'unixepoch')),(1,33,datetime(1250,'unixepoch')),
		(2,33,datetime(1550,'unixepoch')),(1,33,datetime(2100,'unixepoch'));`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rows, err := readPlaytimeReport(context.Background(), db, 1, 1000, 2000)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 3 || rows[0].AccountID != 7 || rows[0].Recorded != 100 || rows[0].Estimated != 0 ||
			rows[1].AccountID != 22 || rows[1].Recorded != 300 || rows[1].Estimated != 300 ||
			rows[1].Overlap != 60 || rows[1].ZeroRows != 1 || rows[1].Samples != 4 ||
			rows[2].AccountID != 33 || rows[2].Recorded != 0 || rows[2].Estimated != 250 {
			t.Fatalf("unexpected report: %+v", rows)
		}
	}
}

func TestPlaytimeReportEmptyAndUnavailable(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	rows, err := readPlaytimeReport(context.Background(), db, 1, 1000, 2000)
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty report: %+v, %v", rows, err)
	}
	if _, err := db.Exec("DROP TABLE stat_snapshots"); err != nil {
		t.Fatal(err)
	}
	if _, err := readPlaytimeReport(context.Background(), db, 1, 1000, 2000); err == nil {
		t.Fatal("missing snapshot table must not look like zero playtime")
	}
}
