package main

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

var trackerEpoch = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func observeSessions(t *testing.T, db *sql.DB, offset time.Duration, observations ...sessionObservation) {
	t.Helper()
	if err := recordSessionObservations(context.Background(), observations, db, defaultServerID, trackerEpoch.Add(offset)); err != nil {
		t.Fatal(err)
	}
}

func checkObservedStats(t *testing.T, db *sql.DB, id, total, count, avg int64) {
	t.Helper()
	stats, err := getSessionStats(context.Background(), db, defaultServerID, id)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalPlaytimeSecs != total || stats.SessionCount != count || stats.AvgSessionSecs != avg {
		t.Fatalf("want total=%d count=%d avg=%d, got %+v", total, count, avg, stats)
	}
}

func TestTrackedSessionNativeTimesAndActiveCheckpoint(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	online := sessionObservation{accountID: 42, online: true, loginAt: trackerEpoch.Add(-3 * time.Second)}
	// Duplicate input cannot create duplicate open rows.
	observeSessions(t, db, 0, online, online)
	observeSessions(t, db, 15*time.Second, online)
	checkObservedStats(t, db, 42, 18, 1, 18)
	history, err := getSessionHistory(context.Background(), db, defaultServerID, 42, 10)
	if err != nil || len(history) != 1 || !history[0].Active || history[0].DurationSecs != 18 {
		t.Fatalf("active history: %+v, %v", history, err)
	}
	total, err := getServerPlaytimeSecs(context.Background(), db, defaultServerID)
	if err != nil || total != 18 {
		t.Fatalf("server total = %d, err = %v", total, err)
	}

	offline := sessionObservation{accountID: 42, disconnectAt: trackerEpoch.Add(22 * time.Second)}
	observeSessions(t, db, 30*time.Second, offline)
	checkObservedStats(t, db, 42, 25, 1, 25)
	history, err = getSessionHistory(context.Background(), db, defaultServerID, 42, 10)
	if err != nil || len(history) != 1 || history[0].Active || history[0].EndedAt != offline.disconnectAt.Format(time.RFC3339) {
		t.Fatalf("closed history: %+v, %v", history, err)
	}
}

func TestTrackedSessionGapAndLateDisconnectDoNotCreditOutage(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	online := sessionObservation{accountID: 7, online: true}
	observeSessions(t, db, 0, online)
	observeSessions(t, db, 15*time.Second, online)
	// No successful observations for ten minutes (dashboard down or DB error).
	observeSessions(t, db, 10*time.Minute, online)
	observeSessions(t, db, 10*time.Minute+15*time.Second, online)
	checkObservedStats(t, db, 7, 30, 2, 15)
	// A disconnect timestamp far beyond the last checkpoint is not evidence
	// that the entire outage was played.
	offline := sessionObservation{accountID: 7, disconnectAt: trackerEpoch.Add(19 * time.Minute)}
	observeSessions(t, db, 20*time.Minute, offline)
	checkObservedStats(t, db, 7, 30, 2, 15)
}

func TestTrackedSessionRelogBetweenPolls(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	online := sessionObservation{accountID: 73, online: true, loginAt: trackerEpoch}
	observeSessions(t, db, 0, online)
	observeSessions(t, db, 15*time.Second, online)
	online.disconnectAt = trackerEpoch.Add(20 * time.Second)
	online.loginAt = trackerEpoch.Add(25 * time.Second)
	observeSessions(t, db, 30*time.Second, online)
	checkObservedStats(t, db, 73, 25, 2, 12)
}

func TestTrackedSessionGracefulShutdownAndRestart(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	online := sessionObservation{accountID: 4, online: true, loginAt: trackerEpoch}
	observeSessions(t, db, 0, online)
	observeSessions(t, db, 15*time.Second, online)
	if err := closeOrphanedSessions(db, defaultServerID); err != nil {
		t.Fatal(err)
	}
	checkObservedStats(t, db, 4, 15, 1, 15)
	// The previous login hint is still recent, but cannot be reused to
	// overlap the recorded span when the dashboard restarts.
	observeSessions(t, db, 25*time.Second, online)
	observeSessions(t, db, 40*time.Second, online)
	checkObservedStats(t, db, 4, 30, 2, 15)
}

func TestTrackedSessionLegacyRecoveryAndDuplicateOpenRows(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	start := trackerEpoch.Format(time.RFC3339)
	for range 2 {
		if _, err := db.Exec(`INSERT INTO play_sessions(server_id,account_id,started_at) VALUES(1,9,?)`, start); err != nil {
			t.Fatal(err)
		}
	}
	for _, offset := range []time.Duration{0, 5 * time.Minute, 10 * time.Minute, 30 * time.Minute} {
		if _, err := db.Exec(`INSERT INTO stat_snapshots(server_id,account_id,snapped_at) VALUES(1,9,?)`,
			trackerEpoch.Add(offset).Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	observeSessions(t, db, 40*time.Minute)
	// Only the contiguous snapshot prefix is recovered. Duplicate legacy
	// rows never add extra time or skew the average.
	checkObservedStats(t, db, 9, 600, 1, 600)
	var open int
	if err := db.QueryRow(`SELECT COUNT(*) FROM play_sessions WHERE ended_at IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("open = %d, err = %v", open, err)
	}
}

func TestTrackedSessionRejectsFutureAndStaleHints(t *testing.T) {
	t.Parallel()
	db := openTestSessionDB(t)
	online := sessionObservation{accountID: 5, online: true, loginAt: trackerEpoch.Add(time.Hour)}
	observeSessions(t, db, 0, online)
	online.loginAt = trackerEpoch.Add(-time.Hour)
	observeSessions(t, db, 15*time.Second, online)
	offline := sessionObservation{accountID: 5, disconnectAt: trackerEpoch.Add(time.Hour)}
	observeSessions(t, db, 30*time.Second, offline)
	checkObservedStats(t, db, 5, 15, 1, 15)
}
