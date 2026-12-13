package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestRedisStatusLifecycle(t *testing.T) {
	server := miniredis.RunT(t)
	t.Setenv("CHARGER_REDIS_URL", "redis://"+server.Addr()+"/0")
	m, err := newMonitor(upstream, "", []string{testDevice})
	if err != nil {
		t.Fatal(err)
	}
	closeCache, err := m.openStatusCache()
	if err != nil {
		t.Fatal(err)
	}
	defer closeCache()
	m.auth = "valid"
	m.refreshMax = time.Second
	station, err := summarize([]byte(goodBody()), testDevice)
	if err != nil {
		t.Fatal(err)
	}
	station.QueriedAt = time.Now().Add(-time.Second).UnixMilli()
	m.cache[testDevice] = station
	h := handler(m, nil)
	read := func(source string) Snapshot {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/status", nil)
		req.Header.Set("X-Local-Query", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 || w.Header().Get("X-Status-Cache") != source {
			t.Fatalf("expected %s: %d %s", source, w.Code, w.Header().Get("X-Status-Cache"))
		}
		var s Snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	read("miss")
	commands := server.CommandCount()
	read("local-hit")
	if server.CommandCount() != commands {
		t.Fatal("L1 hit contacted Redis")
	}
	clearLocalStatus(m)
	read("hit")
	read("local-hit")
	if ttl := server.TTL(m.statusKey()); ttl <= 0 || ttl > time.Second {
		t.Fatal(ttl)
	}
	m.lastCollectedAt++
	m.auth = "expired"
	if read("miss").Summary.Known != 0 {
		t.Fatal("expired session served cached data")
	}
	server.Close()
	read("local-hit")
	clearLocalStatus(m)
	if read("memory").AuthState != "expired" {
		t.Fatal("unexpected fallback")
	}
	if err := server.Restart(); err != nil {
		t.Fatal(err)
	}
	m.redisCache.retryAfter.Store(0)
	m.auth = "valid"
	m.lastCollectedAt++
	read("miss")
	clearLocalStatus(m)
	read("hit")
}

func clearLocalStatus(m *Monitor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statusResponses.entry = encodedStatus{}
}
