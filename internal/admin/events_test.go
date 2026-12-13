package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func eventBatch(at int64, state string, reason status.FailureReason) status.Snapshot {
	return status.Snapshot{AuthState: "valid", LastCollectedAt: at, Stations: []status.Station{{ID: testutil.Device, State: state, FailureReason: reason, Cached: true}}}
}

func TestDeviceEventsAdminGuardAndAllowlist(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, _, err = store.LoadLatest(db); err != nil {
		t.Fatal(err)
	}
	m, err := monitor.New(monitor.Upstream, config.Config{Devices: []string{testutil.Device}})
	if err != nil {
		t.Fatal(err)
	}
	persist := func(s status.Snapshot) {
		t.Helper()
		if err := store.PersistLatest(db, s); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().UnixMilli() - 10
	persist(eventBatch(at, "ok", ""))
	persist(eventBatch(at+1, "error", status.IssueOffline.Reason()))
	bad := eventBatch(at+2, "error", "fixture-upstream-cookie")
	bad.Stations[0].Name, bad.Stations[0].Message = "fixture-patient-name", "fixture-upstream-payload"
	bad.Stations = append(bad.Stations, status.Station{ID: "fixture-invalid-device-id", State: "error"})
	persist(bad)
	var reason, id string
	if err := db.QueryRow("SELECT device_id,reason FROM device_event_head").Scan(&id, &reason); err != nil || id != testutil.Device || reason != string(status.UnknownFailure) {
		t.Fatalf("unexpected event head: %q %q %v", id, reason, err)
	}
	var heads int
	if err := db.QueryRow("SELECT COUNT(*) FROM device_event_head").Scan(&heads); err != nil || heads != 1 {
		t.Fatalf("invalid device ID reached heads: %d %v", heads, err)
	}

	const host, pass = "127.0.0.1:8768", "fixture-admin-password"
	a := Server{DB: db, Settings: &Settings{}}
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
	var body struct{ Events []store.DeviceEvent }
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Events) != 2 || body.Events[0].FromReason != status.IssueOffline.Reason() || body.Events[0].ToReason != status.UnknownFailure {
		t.Fatalf("unexpected admin response %d: %s", w.Code, w.Body.String())
	}
	if got := request(api.New(m, db, nil, nil), "GET", host, pass).Code; got != 404 {
		t.Fatalf("event route exposed on public server: %d", got)
	}
	// An empty demo DB has schema but no synthetic transitions; reads don't seed it.
	if _, err := db.Exec("DELETE FROM device_events"); err != nil {
		t.Fatal(err)
	}
	a.Settings.Demo = true
	if w := request(routes, "GET", host, pass); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"events":[]}` {
		t.Fatalf("unexpected empty demo response %d: %s", w.Code, w.Body.String())
	}
}
