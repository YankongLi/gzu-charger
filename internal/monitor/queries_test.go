package monitor

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func TestHourlyAndFreshnessEndpoints(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := newMonitor(Upstream, "", []string{testutil.Device})
	if err != nil {
		t.Fatal(err)
	}
	m.stats = db
	read := func(path string, code int) string {
		r := httptest.NewRecorder()
		api.New(m, m.stats, nil, nil).ServeHTTP(r, httptest.NewRequest("GET", path, nil))
		if r.Code != code {
			t.Fatalf("%s: %d", path, r.Code)
		}
		return r.Body.String()
	}
	read("/healthz", 503)
	s, err := summarize([]byte(testutil.GoodBody()), testutil.Device)
	if err != nil {
		t.Fatal(err)
	}
	m.auth = "valid"
	m.cache[testutil.Device] = s
	read("/healthz", 200)
	if !strings.Contains(read("/api/query", 200), "1 / 3") {
		t.Fatal("missing shortcut summary")
	}
	snap := m.Snapshot(t.Context())
	snap.LastCollectedAt = time.Now().UnixMilli()
	if err = store.SaveHistory(db, snap); err != nil {
		t.Fatal(err)
	}
	snap.Groups[0].UnknownDevices++
	snap.Groups[0].Free = 0
	if err = store.SaveHistory(db, snap); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read("/api/history?group=我的充电点", 200), ",1,3]") {
		t.Fatal("partial observation overwrote complete one")
	}
	s.QueriedAt = 0
	m.cache[testutil.Device] = s
	read("/healthz", 503)
}
