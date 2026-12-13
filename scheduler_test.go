package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryAfterDeadline(t *testing.T) {
	now := time.Date(2026, 1, 8, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		header string
		delay  time.Duration
		valid  bool
	}{
		{" 45 ", 45 * time.Second, true},
		{"0", 0, true},
		{now.Add(time.Hour).Format(http.TimeFormat), time.Hour, true},
		{now.Add(-time.Hour).Format(http.TimeFormat), 0, true},
		{"99999999999999999999999999", 1<<63 - 1, true},
		{"", 0, false}, {"-1", 0, false}, {"1.5", 0, false}, {"bad date", 0, false},
	} {
		got, valid := retryAfterDeadline(tc.header, now)
		if valid != tc.valid || valid && !got.Equal(now.Add(tc.delay)) {
			t.Errorf("Retry-After %q: got %v, %v", tc.header, got, valid)
		}
	}
}

func TestRateLimitFallbackIncreasesPerRoundAndResets(t *testing.T) {
	var healthy atomic.Bool
	m, _ := mockMonitor(t, func(w http.ResponseWriter, _ *http.Request) {
		if healthy.Load() {
			fmt.Fprint(w, goodBody())
			return
		}
		w.Header().Set("Retry-After", "malformed")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	for i, minutes := range []int{1, 2, 4, 8, 12, 12} {
		before := time.Now()
		if s := m.collect(t.Context()).Stations[0]; s.FailureReason != "rate_limited" || s.ConsecutiveFailures != uint64(i+1) {
			t.Fatalf("round %d: %+v", i, s)
		}
		after := time.Now()
		base := time.Duration(minutes) * time.Minute
		if until := m.gate.deadline(); until.Before(before.Add(base)) || until.After(after.Add(base+base/4)) {
			t.Fatalf("round %d fallback out of bounds: %v", i, until.Sub(before))
		}
		m.gate.until = time.Time{} // advance only the gate; no real waiting
	}
	healthy.Store(true)
	if s := m.collect(t.Context()); s.Summary.Known != 1 || m.gate.streak != 0 {
		t.Fatal("fully healthy round must reset backoff")
	}
	healthy.Store(false)
	m.collect(t.Context())
	if delay := time.Until(m.gate.deadline()); delay < 59*time.Second || delay > 75*time.Second {
		t.Fatalf("fallback after reset: %v", delay)
	}
}

func schedulerMonitor(t *testing.T, ids []string, backup bool, h http.HandlerFunc) *Monitor {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var backups []string
	if backup {
		backups = []string{"PHPSESSID=" + newSession}
	}
	m, err := newMonitor(srv.URL, "PHPSESSID="+oldSession, ids, backups...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.client.CloseIdleConnections)
	return m
}

func fixtureRead(w http.ResponseWriter, id string) {
	fmt.Fprintf(w, `{"code":1,"data":{"equipment_num":%q,"port_count":2,"port_status":[0,2]}}`, id)
}

func waitScheduler(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("fixture condition did not arrive")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRateLimitStopsOtherSlotsButKeepsInFlightRead(t *testing.T) {
	ids := []string{"100001", "100002", "100003", "100004"}
	inFlight, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	m := schedulerMonitor(t, ids, true, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		id := r.URL.Query().Get("equipment_num")
		switch id {
		case ids[0]:
			select {
			case <-inFlight:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case ids[1]:
			close(inFlight)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			fixtureRead(w, id)
		default:
			t.Errorf("unexpected request during cooldown: %s", id)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan Snapshot, 1)
	go func() { done <- m.collect(ctx) }()
	waitScheduler(t, func() bool { return time.Until(m.gate.deadline()) > time.Minute })
	close(release)
	s := <-done
	if s.AuthState != "valid" || s.Summary != (CampusSummary{Free: 1, Total: 2, Known: 1, Unknown: 3}) || s.Groups[0].KnownDevices != 1 || s.Groups[0].UnknownDevices != 3 {
		t.Fatalf("unexpected partial batch: %+v", s)
	}
	if limited := s.Stations[0]; limited.FailureReason != "rate_limited" || limited.ConsecutiveFailures != 1 {
		t.Fatalf("429 observation missing: %+v", limited)
	}
	for _, station := range s.Stations[2:] {
		if station.State != "deferred" || station.FailureReason != rateLimitCooldown || station.ConsecutiveFailures != 0 || station.Free != nil {
			t.Fatalf("deferred station: %+v", station)
		}
	}
	if len(m.sessions) != 2 || m.roundStart != 0 || m.gate.streak != 1 {
		t.Fatal("rate limit rotated or disabled a session, or incremented the wrong streak")
	}
	if skipped := m.collect(t.Context()); !reflect.DeepEqual(s, skipped) {
		t.Fatal("a skipped round modified the snapshot")
	}
	app := handler(m, nil)
	read := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Local-Query", "1")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: got HTTP %d, want %d: %s", path, w.Code, want, w.Body)
		}
		return w
	}
	first := read("/api/status", http.StatusOK)
	var status Snapshot
	if err := json.Unmarshal(first.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode partial status: %v", err)
	}
	if status.Summary != s.Summary || status.AuthState != s.AuthState ||
		len(status.Stations) != len(ids) || status.Stations[0].FailureReason != "rate_limited" {
		t.Fatalf("unexpected HTTP status snapshot: %+v", status)
	}
	for _, station := range status.Stations[2:] {
		if station.State != "deferred" || station.FailureReason != rateLimitCooldown || station.Free != nil {
			t.Fatalf("unexpected deferred station in HTTP response: %+v", station)
		}
	}
	hit := read("/api/status", http.StatusOK)
	if hit.Header().Get("X-Status-Cache") != "local-hit" || hit.Body.String() != first.Body.String() {
		t.Fatal("cache hit did not replay the partial snapshot")
	}
	read("/api/query", http.StatusOK)
	read("/livez", http.StatusOK)
	var coverage readiness
	ready := read("/readyz", http.StatusServiceUnavailable)
	if err := json.Unmarshal(ready.Body.Bytes(), &coverage); err != nil {
		t.Fatalf("decode readiness: %v", err)
	}
	if coverage.State != "partial" || coverage.Auth != "valid" ||
		coverage.Fresh != 1 || coverage.Unknown != 3 || coverage.Total != 4 {
		t.Fatalf("unexpected readiness while upstream is rate limited: %+v", coverage)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("expected one limited call and one already in flight, saw %d", n)
	}
}

func TestRateLimitStopsExpiryRedistribution(t *testing.T) {
	ids := []string{"100001", "100002"}
	expiryRequest := make(chan struct{})
	var calls atomic.Int32
	m := schedulerMonitor(t, ids, true, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 2 {
			t.Error("expiry triggered a retry during cooldown")
			return
		}
		if r.URL.Query().Get("equipment_num") == ids[0] {
			close(expiryRequest)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		select {
		case <-expiryRequest:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	})
	s := m.collect(t.Context())
	if calls.Load() != 2 || len(m.sessions) != 1 || m.sessions[0].number != 2 || m.collection.slots[0].issue != issue401 {
		t.Fatal("401 must disable only its own slot without bypassing the 429 gate")
	}
	if s.AuthState != "configured" || s.Stations[0].FailureReason != rateLimitCooldown || s.Stations[1].FailureReason != "rate_limited" {
		t.Fatalf("unexpected auth and device results: %+v", s)
	}
}

func TestRateLimitUsesLongestDeadlineWithinRound(t *testing.T) {
	var gate collectionGate
	round := roundAdmission{gate: &gate}
	now := time.Now()
	round.throttle("30", now)
	round.throttle("120", now)
	round.throttle("60", now)
	if gate.streak != 1 || !gate.deadline().Equal(now.Add(120*time.Second)) || round.admit(t.Context()) {
		t.Fatal("one round should advance backoff once and honor the longest delay")
	}
}

func TestCooldownSchedulingSurvivesCollectorReload(t *testing.T) {
	for _, tc := range []struct {
		header   string
		cooldown bool
	}{{"120", true}, {"1", false}} {
		t.Run(tc.header, func(t *testing.T) {
			var calls atomic.Int32
			m, _ := mockMonitor(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", tc.header)
				w.WriteHeader(http.StatusTooManyRequests)
			})
			m.refreshMin, m.refreshMax = time.Minute, time.Minute
			c := newCollector(t.Context(), m, Config{Cookie: "PHPSESSID=" + oldSession})
			defer c.stop()
			waitScheduler(t, func() bool { return m.snapshot(t.Context()).NextRefreshAt > 0 })
			until := m.gate.deadline()
			next := m.snapshot(t.Context()).NextRefreshAt
			if tc.cooldown {
				if next != until.UnixMilli() {
					t.Fatalf("next refresh should honor cooldown: %d vs %d", next, until.UnixMilli())
				}
				c.apply([]DeviceGroup{{"reload", []string{testDevice}}}, []string{testDevice}, "PHPSESSID="+newSession, [2]string{})
				waitScheduler(t, func() bool { return m.snapshot(t.Context()).NextRefreshAt > 0 })
				if s := m.snapshot(t.Context()); s.NextRefreshAt != next || s.Groups[0].Name != "reload" || !m.gate.deadline().Equal(until) {
					t.Fatal("reload lost the existing cooldown")
				}
			} else if next < until.Add(58*time.Second).UnixMilli() {
				t.Fatal("cooldown shortened the normal interval")
			}
			if calls.Load() != 1 {
				t.Fatal("new request during cooldown")
			}
		})
	}
}

func TestRoundDeadlinePreservesPartialReadAndFailureStreak(t *testing.T) {
	for _, flush := range []bool{false, true} {
		t.Run(fmt.Sprintf("headers_sent_%t", flush), func(t *testing.T) {
			ids := []string{"100001", "100002", "100003"}
			var phase, calls atomic.Int32
			m := schedulerMonitor(t, ids, false, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				id := r.URL.Query().Get("equipment_num")
				switch {
				case phase.Load() == 1 && id == ids[2]:
					fmt.Fprint(w, `{"code":"EQUIPMENT_OFFLINE"}`)
				case phase.Load() == 2 && id == ids[1]:
					if flush {
						fmt.Fprint(w, `{"code":`)
						w.(http.Flusher).Flush()
					}
					<-r.Context().Done()
				default:
					fixtureRead(w, id)
				}
			})
			first := m.collect(t.Context())
			phase.Store(1)
			m.collect(t.Context())
			phase.Store(2)
			m.roundTimeout = 150 * time.Millisecond
			partial := m.collect(t.Context())
			if partial.Summary != (CampusSummary{Free: 1, Total: 2, Known: 1, Unknown: 2}) || calls.Load() != 8 {
				t.Fatalf("deadline batch: %+v; calls=%d", partial.Summary, calls.Load())
			}
			if s := partial.Stations[1]; s.State != "error" || s.FailureReason != "round_timeout" || s.ConsecutiveFailures != 1 || s.LastSuccessAt == 0 || s.Free != nil {
				t.Fatalf("active timeout not recorded: %+v", s)
			}
			if s := partial.Stations[2]; s.State != "deferred" || s.FailureReason != budgetExhausted || s.ConsecutiveFailures != 1 || s.LastSuccessAt != first.Stations[2].LastSuccessAt || s.Free != nil || s.Total != nil || len(s.Ports) != 0 {
				t.Fatalf("deferred diagnostics: %+v", s)
			}
		})
	}
}

func TestParentCancellationDoesNotPublishPartialBatch(t *testing.T) {
	ids := []string{"100001", "100002"}
	var hold atomic.Bool
	started := make(chan struct{})
	m := schedulerMonitor(t, ids, false, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("equipment_num")
		if id == ids[1] && hold.Load() {
			close(started)
			<-r.Context().Done()
			return
		}
		fixtureRead(w, id)
	})
	before := m.collect(t.Context())
	hold.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan Snapshot, 1)
	go func() { done <- m.collect(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("pending request never started")
	}
	cancel()
	if after := <-done; !reflect.DeepEqual(before, after) {
		t.Fatalf("parent cancellation changed the published batch: %+v", after)
	}
}

func TestRoundTimeoutConfiguration(t *testing.T) {
	for raw, want := range map[string]int{"": 30, "1": 1, " 75 ": 75, "3600": 3600, "0": 0, "-1": 0, "3601": 0, "1.5": 0} {
		cfg, err := loadConfig(func(key string) string {
			if key == "CHARGER_ROUND_TIMEOUT_SECONDS" {
				return raw
			}
			return ""
		})
		if cfg.RoundTimeoutSeconds != want || (err == nil) != (want > 0) {
			t.Errorf("round timeout %q: got %d, %v", raw, cfg.RoundTimeoutSeconds, err)
		}
	}
}
