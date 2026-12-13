package monitor

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func eventBatch(at int64, state string, reason status.FailureReason) status.Snapshot {
	return status.Snapshot{AuthState: "valid", LastCollectedAt: at, Stations: []status.Station{{ID: testutil.Device, State: state, FailureReason: reason, Cached: true}}}
}

func persistEventBatch(t *testing.T, m *Monitor, s status.Snapshot) {
	t.Helper()
	if err := store.PersistLatest(m.stats, s); err != nil {
		t.Fatal(err)
	}
}

func fixtureEvents(t *testing.T, m *Monitor) []store.DeviceEvent {
	t.Helper()
	events, err := store.ReadDeviceEvents(context.Background(), m.stats, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestDeviceEventsLegacyCacheIsNotAnObservation(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UnixMilli() - 100
	legacy, err := json.Marshal(map[string]status.Station{testutil.Device: {ID: testutil.Device, State: "ok", QueriedAt: at}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE latest_batch(id INTEGER PRIMARY KEY, collected INTEGER NOT NULL, stations BLOB NOT NULL);
INSERT INTO latest_batch VALUES(1,?,?)`, at, legacy); err != nil {
		t.Fatal(err)
	}
	m := &Monitor{stats: db, devices: []string{testutil.Device}, cache: make(map[string]status.Station), auth: "configured"}
	if err := m.RestoreLatest(); err != nil {
		t.Fatal(err)
	}
	persistEventBatch(t, m, m.Snapshot(context.Background()))
	persistEventBatch(t, m, eventBatch(at+1, "error", status.IssueOffline.Reason()))
	if got := fixtureEvents(t, m); len(got) != 0 {
		t.Fatalf("legacy cache emitted a transition: %+v", got)
	}
	persistEventBatch(t, m, eventBatch(at+2, "ok", ""))
	if got := fixtureEvents(t, m); len(got) != 1 || got[0].FromState != "error" || got[0].ToState != "ok" {
		t.Fatalf("first new observation did not form a baseline: %+v", got)
	}
}
