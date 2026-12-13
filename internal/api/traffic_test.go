package api

import (
	"net/http/httptest"
	"testing"
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/store"
)

func TestTrafficReachesDashboard(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := monitor.New("http://127.0.0.1", config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	meter, stop, err := store.StartTraffic(db)
	if err != nil {
		t.Fatal(err)
	}
	h := New(m, db, nil, meter)
	for _, path := range []string{"/", "/api/status", "/unknown"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Local-Query", "1")
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	stop() // Flush the pending batch without waiting for the timer.
	report, err := store.ReadTraffic(t.Context(), db, time.Now().In(store.Beijing))
	if err != nil {
		t.Fatal(err)
	}
	if report.TotalRequests != 3 || report.TotalViews != 1 || report.TotalStatus != 1 || report.TotalErrors != 1 {
		t.Fatalf("unexpected traffic totals: %+v", report)
	}
}
