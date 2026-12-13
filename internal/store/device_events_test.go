package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/testutil"
)

func openEventDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, _, err := LoadLatest(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func eventBatch(at int64, state string, reason status.FailureReason) status.Snapshot {
	return status.Snapshot{AuthState: "valid", LastCollectedAt: at, Stations: []status.Station{{ID: testutil.Device, State: state, FailureReason: reason, Cached: true}}}
}

func persistEventBatch(t *testing.T, db *sql.DB, s status.Snapshot) {
	t.Helper()
	if err := PersistLatest(db, s); err != nil {
		t.Fatal(err)
	}
}

func fixtureEvents(t *testing.T, db *sql.DB) []DeviceEvent {
	t.Helper()
	events, err := ReadDeviceEvents(context.Background(), db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestDeviceEventsRestartReplayAndExpiry(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", filepath.Join(t.TempDir(), "events.sqlite"))
	at := time.Now().UnixMilli() - 100
	offline := status.IssueOffline.Reason()
	db := openEventDB(t)
	persistEventBatch(t, db, eventBatch(at, "ok", ""))
	if got := fixtureEvents(t, db); len(got) != 0 {
		t.Fatalf("initial baseline produced events: %+v", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openEventDB(t)
	persistEventBatch(t, db, eventBatch(at+1, "error", offline))
	persistEventBatch(t, db, eventBatch(at+2, "error", offline))
	persistEventBatch(t, db, eventBatch(at+1, "ok", ""))
	persistEventBatch(t, db, eventBatch(at+2, "ok", ""))
	if got := fixtureEvents(t, db); len(got) != 1 || got[0].FromState != "ok" || got[0].ToState != "error" || got[0].ToReason != offline || got[0].ObservedAt != at+1 {
		t.Fatalf("unexpected outage history: %+v", got)
	}
	persistEventBatch(t, db, status.Snapshot{AuthState: "expired", LastCollectedAt: at + 3})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openEventDB(t)
	if stations, _, err := LoadLatest(db); err != nil || len(stations) != 0 || len(fixtureEvents(t, db)) != 1 {
		t.Fatal("expiry should delete only latest_batch")
	}
	persistEventBatch(t, db, eventBatch(at+2, "ok", ""))
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM latest_batch").Scan(&count); err != nil || count != 0 {
		t.Fatalf("replay repopulated the expired snapshot: count=%d, err=%v", count, err)
	}
	for i, state := range []string{"deferred", "pending", "unconfigured", "expired", "unknown", "ok"} {
		s := eventBatch(at+4+int64(i), state, "")
		s.Stations[0].Stale = state == "ok"
		persistEventBatch(t, db, s)
	}
	persistEventBatch(t, db, eventBatch(at+10, "ok", ""))
	persistEventBatch(t, db, status.Snapshot{AuthState: "expired", LastCollectedAt: at + 9})
	var latest int64
	if err := db.QueryRow("SELECT collected FROM latest_batch").Scan(&latest); err != nil || latest != at+10 {
		t.Fatalf("out-of-order expiry changed latest: got %d, err=%v", latest, err)
	}
	got := fixtureEvents(t, db)
	if len(got) != 2 || got[0].FromState != "error" || got[0].FromReason != offline || got[0].ToState != "ok" || got[0].ToReason != "" || got[0].ObservedAt != at+10 || got[1].ObservedAt != at+1 {
		t.Fatalf("want recovery then outage: %+v", got)
	}
}

func TestDeviceEventsRetentionAndBoundedRead(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db := openEventDB(t)
	now := time.Now()
	at := now.UnixMilli() - 10
	old := now.Add(-deviceEventRetention - time.Hour).UnixMilli()
	persistEventBatch(t, db, eventBatch(old-1, "ok", ""))
	persistEventBatch(t, db, eventBatch(old, "error", status.IssueOffline.Reason()))
	// Fill locally at an identical time to check the newest-first tie breaker.
	if _, err := db.Exec(`WITH RECURSIVE series(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM series WHERE n<?)
INSERT INTO device_events(device_id,observed_at,from_state,from_reason,to_state,to_reason)
SELECT ?,?,'ok','','error','unknown' FROM series`, deviceEventRowCap+2, testutil.Device, at-1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO device_events(device_id,observed_at,from_state,from_reason,to_state,to_reason) VALUES(?,?,'ok','','error','unknown')`, testutil.Device, old); err != nil {
		t.Fatal(err)
	}
	persistEventBatch(t, db, eventBatch(at, "ok", ""))
	var count, oldest int64
	if err := db.QueryRow("SELECT COUNT(*), MIN(observed_at) FROM device_events").Scan(&count, &oldest); err != nil || count != deviceEventRowCap || oldest != at-1 {
		t.Fatalf("retention: count=%d oldest=%d err=%v", count, oldest, err)
	}
	got := fixtureEvents(t, db)
	if len(got) != deviceEventReadLimit || got[0].ObservedAt != at || got[0].FromReason != status.IssueOffline.Reason() {
		t.Fatalf("old head should survive retention; got %d events", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].ID <= got[i].ID || got[i].ObservedAt != at-1 {
			t.Fatalf("ordering at row %d: %+v", i, got[i])
		}
	}
	later, err := ReadDeviceEvents(context.Background(), db, now.Add(deviceEventRetention+time.Hour))
	if err != nil || len(later) != 0 {
		t.Fatalf("aged-out history still readable: %d, %v", len(later), err)
	}
}

func TestDeviceEventsRollbackWithLatest(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db := openEventDB(t)
	at := time.Now().UnixMilli() - 10
	persistEventBatch(t, db, eventBatch(at, "ok", ""))
	if _, err := db.Exec(`CREATE TRIGGER reject_latest BEFORE INSERT ON latest_batch BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	s := eventBatch(at+1, "error", status.IssueOffline.Reason())
	if err := PersistLatest(db, s); err == nil || len(fixtureEvents(t, db)) != 0 {
		t.Fatalf("expected atomic rollback, err=%v", err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_latest"); err != nil {
		t.Fatal(err)
	}
	persistEventBatch(t, db, s)
	if got := fixtureEvents(t, db); len(got) != 1 || got[0].FromState != "ok" {
		t.Fatalf("rollback did not preserve head/watermark: %+v", got)
	}
}
