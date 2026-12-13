package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHourlyAndFreshnessEndpoints(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := openStats()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := newMonitor(upstream, "", []string{testDevice})
	if err != nil {
		t.Fatal(err)
	}
	m.stats = db
	read := func(path string, code int) string {
		r := httptest.NewRecorder()
		handler(m, nil).ServeHTTP(r, httptest.NewRequest("GET", path, nil))
		if r.Code != code {
			t.Fatalf("%s: %d", path, r.Code)
		}
		return r.Body.String()
	}
	read("/healthz", 503)
	s, err := summarize([]byte(goodBody()), testDevice)
	if err != nil {
		t.Fatal(err)
	}
	m.auth = "valid"
	m.cache[testDevice] = s
	read("/healthz", 200)
	if !strings.Contains(read("/api/query", 200), "1 / 3") {
		t.Fatal("missing shortcut summary")
	}
	snap := m.snapshot(t.Context())
	snap.LastCollectedAt = time.Now().UnixMilli()
	if err = saveHistory(db, snap); err != nil {
		t.Fatal(err)
	}
	snap.Groups[0].UnknownDevices++
	snap.Groups[0].Free = 0
	if err = saveHistory(db, snap); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read("/api/history?group=我的充电点", 200), ",1,3]") {
		t.Fatal("partial observation overwrote complete one")
	}
	s.QueriedAt = 0
	m.cache[testDevice] = s
	read("/healthz", 503)
}
