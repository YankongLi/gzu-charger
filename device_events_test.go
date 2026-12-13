package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openEventMonitor(t *testing.T) *Monitor {
	t.Helper()
	db, err := openStats()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m := &Monitor{stats: db, devices: []string{testDevice}, cache: make(map[string]Station)}
	if err := m.restoreLatest(); err != nil {
		t.Fatal(err)
	}
	return m
}

func eventBatch(at int64, state string, reason failureReason) Snapshot {
	return Snapshot{AuthState: "valid", LastCollectedAt: at, Stations: []Station{{ID: testDevice, State: state, FailureReason: reason, Cached: true}}}
}

func persistEventBatch(t *testing.T, m *Monitor, s Snapshot) {
	t.Helper()
	if err := m.persistLatest(s); err != nil {
		t.Fatal(err)
	}
}

func fixtureEvents(t *testing.T, m *Monitor) []deviceEvent {
	t.Helper()
	events, err := readDeviceEvents(context.Background(), m.stats, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestDeviceEventsRestartReplayAndExpiry(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", filepath.Join(t.TempDir(), "events.sqlite"))
	at := time.Now().UnixMilli() - 100
	offline := failureReasons[issueOffline]
	m := openEventMonitor(t)
	persistEventBatch(t, m, eventBatch(at, "ok", ""))
	if got := fixtureEvents(t, m); len(got) != 0 {
		t.Fatalf("initial baseline produced events: %+v", got)
	}
	if err := m.stats.Close(); err != nil {
		t.Fatal(err)
	}
	m = openEventMonitor(t)
	persistEventBatch(t, m, eventBatch(at+1, "error", offline))
	persistEventBatch(t, m, eventBatch(at+2, "error", offline))
	persistEventBatch(t, m, eventBatch(at+1, "ok", ""))
	persistEventBatch(t, m, eventBatch(at+2, "ok", ""))
	if got := fixtureEvents(t, m); len(got) != 1 || got[0].FromState != "ok" || got[0].ToState != "error" || got[0].ToReason != offline || got[0].ObservedAt != at+1 {
		t.Fatalf("unexpected outage history: %+v", got)
	}
	persistEventBatch(t, m, Snapshot{AuthState: "expired", LastCollectedAt: at + 3})
	if err := m.stats.Close(); err != nil {
		t.Fatal(err)
	}
	m = openEventMonitor(t)
	if len(m.cache) != 0 || len(fixtureEvents(t, m)) != 1 {
		t.Fatal("expiry should delete only latest_batch")
	}
	persistEventBatch(t, m, eventBatch(at+2, "ok", ""))
	var count int
	if err := m.stats.QueryRow("SELECT COUNT(*) FROM latest_batch").Scan(&count); err != nil || count != 0 {
		t.Fatalf("replay repopulated the expired snapshot: count=%d, err=%v", count, err)
	}
	for i, state := range []string{"deferred", "pending", "unconfigured", "expired", "unknown", "ok"} {
		s := eventBatch(at+4+int64(i), state, "")
		s.Stations[0].Stale = state == "ok"
		persistEventBatch(t, m, s)
	}
	persistEventBatch(t, m, eventBatch(at+10, "ok", ""))
	persistEventBatch(t, m, Snapshot{AuthState: "expired", LastCollectedAt: at + 9})
	var latest int64
	if err := m.stats.QueryRow("SELECT collected FROM latest_batch").Scan(&latest); err != nil || latest != at+10 {
		t.Fatalf("out-of-order expiry changed latest: got %d, err=%v", latest, err)
	}
	got := fixtureEvents(t, m)
	if len(got) != 2 || got[0].FromState != "error" || got[0].FromReason != offline || got[0].ToState != "ok" || got[0].ToReason != "" || got[0].ObservedAt != at+10 || got[1].ObservedAt != at+1 {
		t.Fatalf("want recovery then outage: %+v", got)
	}
}

func TestDeviceEventsLegacyCacheIsNotAnObservation(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := openStats()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Now().UnixMilli() - 100
	legacy, err := json.Marshal(map[string]Station{testDevice: {ID: testDevice, State: "ok", QueriedAt: at}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE latest_batch(id INTEGER PRIMARY KEY, collected INTEGER NOT NULL, stations BLOB NOT NULL);
INSERT INTO latest_batch VALUES(1,?,?)`, at, legacy); err != nil {
		t.Fatal(err)
	}
	m := &Monitor{stats: db, devices: []string{testDevice}, cache: make(map[string]Station), auth: "configured"}
	if err := m.restoreLatest(); err != nil {
		t.Fatal(err)
	}
	persistEventBatch(t, m, m.snapshot(context.Background()))
	persistEventBatch(t, m, eventBatch(at+1, "error", failureReasons[issueOffline]))
	if got := fixtureEvents(t, m); len(got) != 0 {
		t.Fatalf("legacy cache emitted a transition: %+v", got)
	}
	persistEventBatch(t, m, eventBatch(at+2, "ok", ""))
	if got := fixtureEvents(t, m); len(got) != 1 || got[0].FromState != "error" || got[0].ToState != "ok" {
		t.Fatalf("first new observation did not form a baseline: %+v", got)
	}
}

func TestDeviceEventsRetentionAndBoundedRead(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	m := openEventMonitor(t)
	now := time.Now()
	at := now.UnixMilli() - 10
	old := now.Add(-deviceEventRetention - time.Hour).UnixMilli()
	persistEventBatch(t, m, eventBatch(old-1, "ok", ""))
	persistEventBatch(t, m, eventBatch(old, "error", failureReasons[issueOffline]))
	// Fill locally at an identical time to check the newest-first tie breaker.
	if _, err := m.stats.Exec(`WITH RECURSIVE series(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM series WHERE n<?)
INSERT INTO device_events(device_id,observed_at,from_state,from_reason,to_state,to_reason)
SELECT ?,?,'ok','','error','unknown' FROM series`, deviceEventRowCap+2, testDevice, at-1); err != nil {
		t.Fatal(err)
	}
	if _, err := m.stats.Exec(`INSERT INTO device_events(device_id,observed_at,from_state,from_reason,to_state,to_reason) VALUES(?,?,'ok','','error','unknown')`, testDevice, old); err != nil {
		t.Fatal(err)
	}
	persistEventBatch(t, m, eventBatch(at, "ok", ""))
	var count, oldest int64
	if err := m.stats.QueryRow("SELECT COUNT(*), MIN(observed_at) FROM device_events").Scan(&count, &oldest); err != nil || count != deviceEventRowCap || oldest != at-1 {
		t.Fatalf("retention: count=%d oldest=%d err=%v", count, oldest, err)
	}
	got := fixtureEvents(t, m)
	if len(got) != deviceEventReadLimit || got[0].ObservedAt != at || got[0].FromReason != failureReasons[issueOffline] {
		t.Fatalf("old head should survive retention; got %d events", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].ID <= got[i].ID || got[i].ObservedAt != at-1 {
			t.Fatalf("ordering at row %d: %+v", i, got[i])
		}
	}
	later, err := readDeviceEvents(context.Background(), m.stats, now.Add(deviceEventRetention+time.Hour))
	if err != nil || len(later) != 0 {
		t.Fatalf("aged-out history still readable: %d, %v", len(later), err)
	}
}

func TestDeviceEventsRollbackWithLatest(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	m := openEventMonitor(t)
	at := time.Now().UnixMilli() - 10
	persistEventBatch(t, m, eventBatch(at, "ok", ""))
	if _, err := m.stats.Exec(`CREATE TRIGGER reject_latest BEFORE INSERT ON latest_batch BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	s := eventBatch(at+1, "error", failureReasons[issueOffline])
	if err := m.persistLatest(s); err == nil || len(fixtureEvents(t, m)) != 0 {
		t.Fatalf("expected atomic rollback, err=%v", err)
	}
	if _, err := m.stats.Exec("DROP TRIGGER reject_latest"); err != nil {
		t.Fatal(err)
	}
	persistEventBatch(t, m, s)
	if got := fixtureEvents(t, m); len(got) != 1 || got[0].FromState != "ok" {
		t.Fatalf("rollback did not preserve head/watermark: %+v", got)
	}
}

func TestDeviceEventsAdminGuardAndAllowlist(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	m := openEventMonitor(t)
	at := time.Now().UnixMilli() - 10
	persistEventBatch(t, m, eventBatch(at, "ok", ""))
	persistEventBatch(t, m, eventBatch(at+1, "error", failureReasons[issueOffline]))
	bad := eventBatch(at+2, "error", "fixture-upstream-cookie")
	bad.Stations[0].Name, bad.Stations[0].Message = "fixture-patient-name", "fixture-upstream-payload"
	bad.Stations = append(bad.Stations, Station{ID: "fixture-invalid-device-id", State: "error"})
	persistEventBatch(t, m, bad)
	var reason, id string
	if err := m.stats.QueryRow("SELECT device_id,reason FROM device_event_head").Scan(&id, &reason); err != nil || id != testDevice || reason != string(unknownFailure) {
		t.Fatalf("unexpected event head: %q %q %v", id, reason, err)
	}
	var heads int
	if err := m.stats.QueryRow("SELECT COUNT(*) FROM device_event_head").Scan(&heads); err != nil || heads != 1 {
		t.Fatalf("invalid device ID reached heads: %d %v", heads, err)
	}

	const host, pass = "127.0.0.1:8768", "fixture-admin-password"
	a := adminServer{db: m.stats, config: &adminConfig{}}
	routes := a.routes(host, "8768", pass)
	request := func(h http.Handler, method, hostname, password string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+hostname+"/events", nil)
		r.Header.Set("Cookie", "PHPSESSID=fixture-request-cookie")
		if password != "" {
			r.SetBasicAuth("admin", password)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), "fixture-") || strings.Contains(w.Body.String(), "PHPSESSID") {
			t.Fatalf("response leaked fixture input: %s", w.Body.String())
		}
		return w
	}
	for _, tc := range []struct {
		method, host, pass string
		want               int
	}{{"GET", host, "", 401}, {"GET", host, "wrong", 401}, {"GET", "outside.example", pass, 403}, {"POST", host, pass, 405}} {
		if got := request(routes, tc.method, tc.host, tc.pass).Code; got != tc.want {
			t.Fatalf("%s %s: got %d want %d", tc.method, tc.host, got, tc.want)
		}
	}
	w := request(routes, "GET", host, pass)
	var body struct{ Events []deviceEvent }
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Events) != 2 || body.Events[0].FromReason != failureReasons[issueOffline] || body.Events[0].ToReason != unknownFailure {
		t.Fatalf("unexpected admin response %d: %s", w.Code, w.Body.String())
	}
	if got := request(handler(m, nil), "GET", host, pass).Code; got != 404 {
		t.Fatalf("event route exposed on public server: %d", got)
	}
	// An empty demo DB has schema but no synthetic transitions; reads don't seed it.
	if _, err := m.stats.Exec("DELETE FROM device_events"); err != nil {
		t.Fatal(err)
	}
	a.config.demo = true
	if w := request(routes, "GET", host, pass); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"events":[]}` {
		t.Fatalf("unexpected empty demo response %d: %s", w.Code, w.Body.String())
	}
}
