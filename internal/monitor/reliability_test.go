package monitor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func TestReliabilityOfflineCoverageRecoveryAndPersistence(t *testing.T) {
	ids := []string{"90000001", "90000002", "90000003", "90000004", "90000005", "90000006", "90000007"}
	const private = "UPSTREAM_PRIVATE_FAILURE_DETAILS"
	var phase, calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		id := r.URL.Query().Get("equipment_num")
		p := phase.Load()
		if (p == 1 && id == ids[5]) || ((p == 1 || p == 2) && id == ids[6]) {
			fmt.Fprintf(w, `{"code":"EQUIPMENT_OFFLINE","msg":%q,"data":[%q]}`, private, testutil.OldSession)
			return
		}
		fmt.Fprintf(w, `{"code":1,"data":{"equipment_num":%q,"port_count":2,"port_status":[0,2]}}`, id)
	}))
	defer srv.Close()
	newFixture := func() *Monitor {
		t.Helper()
		m, err := newMonitor(srv.URL, "PHPSESSID="+testutil.OldSession, ids)
		if err != nil {
			t.Fatal(err)
		}
		m.groups = []config.DeviceGroup{{Name: "All", DeviceIDs: ids}, {Name: "Overlap", DeviceIDs: ids[3:]}}
		t.Cleanup(m.client.CloseIdleConnections)
		return m
	}
	m := newFixture()
	first := m.collect(t.Context())
	if first.Summary.Known != 7 || first.Summary.Free != 7 {
		t.Fatalf("initial batch: %+v", first.Summary)
	}
	phase.Store(1)
	partial := m.collect(t.Context())
	if partial.Summary != (status.CampusSummary{Free: 5, Total: 10, Known: 5, Unknown: 2}) || partial.AuthState != "valid" {
		t.Fatalf("offline batch: %+v, auth=%s", partial.Summary, partial.AuthState)
	}
	for _, i := range []int{5, 6} {
		s := partial.Stations[i]
		if s.State != "error" || s.Message != "设备离线" || s.FailureReason != "equipment_offline" ||
			s.LastSuccessAt != first.Stations[i].QueriedAt || s.ConsecutiveFailures != 1 ||
			s.Total != nil || s.Free != nil || len(s.Ports) != 0 {
			t.Fatalf("offline station: %+v", s)
		}
	}
	if v := m.CollectionView(false); v.State != "partial" || v.Known != 5 || v.Unknown != 2 || v.Total != 7 || v.Slots[0].Detail != "设备离线" {
		t.Fatalf("admin partial batch: %+v", v)
	}

	app := api.New(m, m.stats, nil, nil)
	read := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("X-Local-Query", "1")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, request)
		body := w.Body.String()
		if w.Code != want || strings.Contains(body, private) || strings.Contains(body, testutil.OldSession) || strings.Contains(body, "EQUIPMENT_OFFLINE") {
			t.Fatalf("unexpected %s response: %d %s", path, w.Code, body)
		}
		return w
	}
	ready := func(want int, state string, fresh int) {
		t.Helper()
		var r status.Readiness
		w := read("/readyz", want)
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || r.State != state || r.Fresh != fresh || r.Total != 7 || r.Unknown != 7-fresh {
			t.Fatalf("readiness response: %v %+v", err, r)
		}
	}
	before := calls.Load()
	read("/livez", 200)
	read("/healthz", 200)
	ready(503, "partial", 5)
	m.readyMinPercent = 70
	ready(200, "ready", 5)
	m.readyMinPercent = 0
	if w := read("/api/status", 200); !strings.Contains(w.Body.String(), `"failure_reason":"equipment_offline"`) {
		t.Fatal("offline reason missing from status")
	}
	if calls.Load() != before {
		t.Fatal("a read endpoint made an upstream request")
	}

	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.stats = db
	if err = m.RestoreLatest(); err != nil {
		t.Fatal(err)
	}
	if err = store.PersistLatest(m.stats, partial); err != nil {
		t.Fatal(err)
	}
	restarted := newFixture()
	restarted.stats = db
	if err = restarted.RestoreLatest(); err != nil {
		t.Fatal(err)
	}
	if s := restarted.cache[ids[6]]; s.ConsecutiveFailures != 1 || s.LastSuccessAt != first.Stations[6].QueriedAt || s.FailureReason != "equipment_offline" {
		t.Fatalf("diagnostics not restored: %+v", s)
	}
	phase.Store(2)
	recovered := restarted.collect(t.Context())
	if s := recovered.Stations[5]; s.State != "ok" || s.ConsecutiveFailures != 0 || s.FailureReason != "" || s.LastSuccessAt != s.QueriedAt {
		t.Fatalf("streak did not clear: %+v", s)
	}
	if s := recovered.Stations[6]; s.ConsecutiveFailures != 2 || s.LastSuccessAt != first.Stations[6].QueriedAt {
		t.Fatalf("streak did not survive restart: %+v", s)
	}
	m = restarted
	app = api.New(m, m.stats, nil, nil)
	ready(200, "ready", 6)
}

func TestReliabilityFreshnessBoundaryAndUniqueCoverage(t *testing.T) {
	m, err := newMonitor("http://127.0.0.1", "PHPSESSID="+testutil.OldSession, []string{"a", "b", "a"})
	if err != nil {
		t.Fatal(err)
	}
	m.groups = []config.DeviceGroup{{Name: "A", DeviceIDs: []string{"a"}}, {Name: "B", DeviceIDs: []string{"a", "b"}}}
	m.refreshMin, m.refreshMax = time.Minute, 2*time.Minute
	queryAt := time.UnixMilli(1_700_000_000_000)
	boundary := queryAt.Add(4 * time.Minute)
	m.lastCollectedAt, m.collection.last = queryAt.Add(time.Second).UnixMilli(), queryAt.Add(time.Second).UnixMilli()
	one := 1
	m.cache["a"] = status.Station{ID: "a", State: "ok", QueriedAt: queryAt.UnixMilli(), Free: &one, Total: &one}
	m.cache["b"] = status.Station{ID: "b", State: "ok", QueriedAt: queryAt.Add(time.Second).UnixMilli(), Free: &one, Total: &one}
	for _, tc := range []struct {
		now          time.Time
		known        int
		admin, ready string
		firstIsStale bool
	}{
		{boundary.Add(-time.Nanosecond), 2, "healthy", "ready", false},
		{boundary, 1, "partial", "partial", true},
		{boundary.Add(time.Second), 0, "stale", "stale", true},
	} {
		s := m.snapshotLocked(tc.now)
		v := m.collectionViewLocked(false, tc.now)
		r := m.readinessLocked(tc.now)
		if s.Summary.Known != tc.known || s.Summary.Free != tc.known || s.Summary.Unknown != 2-tc.known || len(s.Stations) != 2 ||
			s.Stations[0].Stale != tc.firstIsStale || v.Total != 2 || v.Known != tc.known || v.State != tc.admin ||
			r.Total != 2 || r.Fresh != tc.known || r.State != tc.ready {
			t.Fatalf("at %s: summary=%+v admin=%+v ready=%+v", tc.now, s.Summary, v, r)
		}
	}
}

func TestReliabilityProbesWithNoFreshData(t *testing.T) {
	m, err := newMonitor("http://127.0.0.1", "", []string{"synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	app := api.New(m, m.stats, nil, nil)
	for _, tc := range []struct{ auth, state string }{
		{"unconfigured", "unconfigured"}, {"configured", "pending"}, {"valid", "stale"}, {"expired", "expired"},
	} {
		m.auth = tc.auth
		if tc.state == "stale" {
			one := 1
			m.cache["synthetic"] = status.Station{ID: "synthetic", State: "ok", QueriedAt: time.Now().Add(-time.Hour).UnixMilli(), Free: &one, Total: &one}
		}
		for _, path := range []string{"/livez", "/readyz", "/healthz"} {
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			want := 503
			if path == "/livez" {
				want = 200
			}
			if w.Code != want || (path == "/readyz" && !strings.Contains(w.Body.String(), `"state":"`+tc.state+`"`)) {
				t.Fatalf("%s %s: %d %s", tc.auth, path, w.Code, w.Body.String())
			}
		}
	}
}
