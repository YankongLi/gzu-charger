package monitor

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/testutil"
)

func TestSessionRedistribution(t *testing.T) {
	const third = "cccccccccccccccccccccccc"
	for _, tc := range []struct {
		name       string
		status     int
		allExpired bool
		want       []string
		state      string
	}{
		{"switch once then stay on third", 401, false, []string{testutil.OldSession, testutil.NewSession, third, third}, "valid"},
		{"all exhausted stop collecting", 401, true, []string{testutil.OldSession, testutil.NewSession, third}, "expired"},
		{"forbidden keeps same slot", 403, false, []string{testutil.OldSession, testutil.NewSession}, "configured"},
		{"rate limit stops all slots", 429, false, []string{testutil.OldSession}, "configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := r.Cookie("PHPSESSID")
				if err != nil {
					t.Error(err)
					return
				}
				calls = append(calls, c.Value)
				if c.Value == third && !tc.allExpired {
					fmt.Fprint(w, testutil.GoodBody())
					return
				}
				if c.Value == testutil.NewSession && tc.status == 401 {
					fmt.Fprint(w, `{"code":"INVALID_TOKEN"}`)
					return
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			m, err := newMonitor(server.URL, "PHPSESSID="+testutil.OldSession, []string{testutil.Device}, "PHPSESSID="+testutil.NewSession, "PHPSESSID="+third)
			if err != nil {
				t.Fatal(err)
			}
			defer m.client.CloseIdleConnections()
			m.collect(t.Context())
			s := m.collect(t.Context())
			if s.AuthState != tc.state || !reflect.DeepEqual(tc.want, calls) {
				t.Fatalf("state %s, requests %d", s.AuthState, len(calls))
			}
		})
	}
}

func TestThreeConcurrentSessionsSplitAndRecoverDevices(t *testing.T) {
	ids := []string{"100001", "100002", "100003", "100004", "100005", "100006"}
	third := "cccccccccccccccccccccccc"
	arrived := make(chan string, 6)
	release := make(chan struct{})
	var mu sync.Mutex
	counts := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("PHPSESSID")
		if err != nil {
			t.Error(err)
			return
		}
		id := r.URL.Query().Get("equipment_num")
		mu.Lock()
		counts[id]++
		mu.Unlock()
		select {
		case <-release:
		default:
			arrived <- c.Value
			<-release
		}
		if c.Value == testutil.OldSession {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, strings.ReplaceAll(testutil.GoodBody(), testutil.Device, id))
	}))
	defer srv.Close()
	m, err := newMonitor(srv.URL, "PHPSESSID="+testutil.OldSession, ids, "PHPSESSID="+testutil.NewSession, "PHPSESSID="+third)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan status.Snapshot, 1)
	go func() { done <- m.collect(t.Context()) }()
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		select {
		case slot := <-arrived:
			seen[slot] = true
		case <-time.After(time.Second):
			close(release)
			t.Fatal("three sessions did not run concurrently")
		}
	}
	close(release)
	s := <-done
	if len(seen) != 3 || s.Summary.Known != 6 || len(m.sessions) != 2 {
		t.Fatal("expected three distinct sessions and complete recovery")
	}
	mu.Lock()
	defer mu.Unlock()
	for i, id := range ids {
		want := 1
		if i == 0 {
			want = 2
		}
		if counts[id] != want {
			t.Fatalf("%s: requests %d, want %d", id, counts[id], want)
		}
	}
}
