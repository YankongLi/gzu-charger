package monitor

import (
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func TestActiveVisitsSurviveRestartAndIgnoreStaleCache(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", filepath.Join(t.TempDir(), "test.sqlite"))
	m, err := newMonitor(Upstream, "", []string{testutil.Device})
	if err != nil {
		t.Fatal(err)
	}
	m.stats, err = store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { m.stats.Close() }()
	h := api.New(m, m.stats, nil, nil)
	send := func(id string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/active", nil)
		r.Header.Set("X-Visitor-ID", id)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("status %d, want %d", w.Code, want)
		}
	}
	const first = "00000000000000000000000000000001"
	const second = "00000000000000000000000000000002"
	send(first, 204)
	m.auth = "valid"
	station, err := summarize([]byte(testutil.GoodBody()), testutil.Device)
	if err != nil {
		t.Fatal(err)
	}
	m.cache[testutil.Device] = station
	send(first, 200)
	m.stats.Close()
	m.stats, err = store.Open()
	if err != nil {
		t.Fatal(err)
	}
	h = api.New(m, m.stats, nil, nil)
	send(first, 200)
	send(second, 200)
	station.QueriedAt = time.Now().Add(-24 * time.Hour).UnixMilli()
	m.cache[testutil.Device] = station
	send("00000000000000000000000000000003", 204)
	var got int
	err = m.stats.QueryRow("SELECT COUNT(*) FROM daily_visits WHERE day=?", time.Now().In(store.Beijing).Format(time.DateOnly)).Scan(&got)
	if err != nil || got != 2 {
		t.Fatalf("visitors %d: %v", got, err)
	}
}
