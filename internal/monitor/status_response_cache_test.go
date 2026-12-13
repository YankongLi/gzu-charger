package monitor

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/go-redis/v9"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
)

func statusFixture(n int) *Monitor {
	m := &Monitor{auth: "valid", refreshMin: time.Minute, refreshMax: 2 * time.Minute, cache: make(map[string]status.Station, n)}
	now := time.Now().UnixMilli()
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("148901%04d", i)
		total, free := 10, 4
		ports := make([]status.Port, total)
		for j := range ports {
			code := 0
			if j >= free {
				code = 1
			}
			ports[j] = status.Port{Number: j + 1, Status: code, Label: labels[code]}
		}
		m.devices = append(m.devices, id)
		m.cache[id] = status.Station{ID: id, Name: "充电点", State: "ok", Total: &total, Free: &free, QueriedAt: now, Ports: ports}
	}
	m.groups = []config.DeviceGroup{{Name: "测试组", DeviceIDs: m.devices}}
	return m
}

func readStatusFixture(t *testing.T, m *Monitor, source string) ([]byte, status.Snapshot) {
	t.Helper()
	raw, gotSource, err := m.StatusResponse(context.Background())
	if err != nil || gotSource != source {
		t.Fatalf("status source=%q, err=%v; want %q", gotSource, err, source)
	}
	var snap status.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	return raw, snap
}

func TestStatusResponseFreshness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := statusFixture(2)
		m.refreshMax = 750 * time.Millisecond
		first := m.cache[m.devices[0]]
		first.QueriedAt -= 1000
		m.cache[first.ID] = first
		raw, initial := readStatusFixture(t, m, "memory")
		if initial.Summary.Known != 2 || !m.statusResponses.entry.expiresAt.Equal(time.Now().Add(500*time.Millisecond)) {
			t.Fatal("entry must expire at the earliest device boundary, using the exact refresh interval")
		}
		time.Sleep(500*time.Millisecond - time.Nanosecond)
		hot, _ := readStatusFixture(t, m, "local-hit")
		if !bytes.Equal(raw, hot) || &raw[0] != &hot[0] {
			t.Fatal("hot read did not reuse the encoded bytes")
		}
		time.Sleep(2 * time.Nanosecond)
		_, fresh := readStatusFixture(t, m, "memory")
		if !fresh.Stations[0].Stale || fresh.Stations[1].Stale || fresh.Summary.Known != 1 || fresh.Groups[0].KnownDevices != 1 {
			t.Fatalf("boundary did not update station, summary and group together: %#v", fresh)
		}
		time.Sleep(time.Second)
		_, stale := readStatusFixture(t, m, "memory")
		if stale.Summary.Known != 0 || !m.statusResponses.entry.expiresAt.Equal(time.Now().Add(30*time.Second)) {
			t.Fatal("fully stale response should use the capped lifetime")
		}
		time.Sleep(30 * time.Second)
		readStatusFixture(t, m, "memory") // Equality is a miss, not a sliding hit.
	})
}

// Synthetic hooks let the tests pause Redis I/O without real sockets or sleeps.
type statusRedisTestHook func(context.Context, redis.Cmder) error

func (h statusRedisTestHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h statusRedisTestHook) ProcessHook(_ redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := h(ctx, cmd)
		cmd.SetErr(err)
		return err
	}
}
func (h statusRedisTestHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func useStatusRedisHook(t *testing.T, m *Monitor, hook statusRedisTestHook) {
	t.Helper()
	c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = c.Close() })
	c.AddHook(hook)
	m.redisCache = &statusCache{client: c, prefix: "test"}
}

func TestStatusResponseCoalescesWithCanceledReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := statusFixture(2)
		var gets, sets atomic.Int32
		started, release := make(chan struct{}), make(chan struct{})
		useStatusRedisHook(t, m, func(ctx context.Context, cmd redis.Cmder) error {
			if cmd.Name() == "set" {
				sets.Add(1)
				return nil
			}
			if gets.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return redis.Nil
		})
		leader, cancelLeader := context.WithCancel(context.Background())
		defer cancelLeader()
		waiter, cancelWaiter := context.WithCancel(context.Background())
		defer cancelWaiter()
		errs := make(chan error, 2)
		read := func(ctx context.Context) { _, _, err := m.StatusResponse(ctx); errs <- err }
		go read(leader)
		<-started
		go read(waiter)
		const readers = 12
		type result struct {
			raw    []byte
			source string
			err    error
		}
		results := make(chan result, readers)
		for range readers {
			go func() {
				raw, source, err := m.StatusResponse(context.Background())
				results <- result{raw, source, err}
			}()
		}
		synctest.Wait()
		cancelLeader()
		cancelWaiter()
		if err := <-errs; !errors.Is(err, context.Canceled) {
			t.Errorf("waiter returned %v", err)
		}
		close(release)
		if err := <-errs; !errors.Is(err, context.Canceled) {
			t.Errorf("leader returned %v", err)
		}
		for range readers {
			r := <-results
			if r.err != nil || r.source != "local-hit" || len(r.raw) == 0 || &r.raw[0] != &m.statusResponses.entry.raw[0] {
				t.Errorf("waiter did not share the encoded response: source=%q err=%v", r.source, r.err)
			}
		}
		if gets.Load() != 1 || sets.Load() != 1 {
			t.Fatalf("coalesced fill did %d GETs and %d SETs", gets.Load(), sets.Load())
		}
	})
}

func TestStatusResponseRedisTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := statusFixture(1)
		var reads int
		useStatusRedisHook(t, m, func(ctx context.Context, cmd redis.Cmder) error {
			reads++
			<-ctx.Done()
			return ctx.Err()
		})
		start := time.Now()
		_, snap := readStatusFixture(t, m, "memory")
		if time.Since(start) != statusRedisBudget || snap.Summary.Known != 1 {
			t.Fatal("did not fall back to in-memory snapshot at Redis deadline")
		}
		readStatusFixture(t, m, "local-hit")
		clearLocalStatus(m)
		readStatusFixture(t, m, "memory")
		if reads != 1 {
			t.Fatalf("timeout backoff made %d Redis requests; want 1", reads)
		}
	})
}

func TestStatusResponseRejectsObsoleteRedisHit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := statusFixture(1)
		initial, _ := readStatusFixture(t, m, "memory")
		clearLocalStatus(m)
		started, release := make(chan struct{}), make(chan struct{})
		var gets int
		useStatusRedisHook(t, m, func(ctx context.Context, cmd redis.Cmder) error {
			if cmd.Name() == "set" {
				return nil
			}
			gets++
			if gets > 1 {
				return redis.Nil
			}
			close(started)
			<-release
			value := binary.BigEndian.AppendUint64(nil, uint64(time.Now().Add(time.Minute/2).UnixNano()))
			cmd.(*redis.StringCmd).SetVal(string(append(value, initial...)))
			return nil
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			raw, source, err := m.StatusResponse(context.Background())
			var snap status.Snapshot
			if err != nil || source != "miss" || json.Unmarshal(raw, &snap) != nil || snap.Stations[0].Name != "new" {
				t.Errorf("old Redis data escaped after publication: source=%q err=%v raw=%s", source, err, raw)
			}
		}()
		<-started
		m.mu.Lock()
		station := m.cache[m.devices[0]]
		station.Name = "new"
		m.cache[station.ID] = station
		m.statusRevision++ // A publication can retain every value in the old tuple.
		m.mu.Unlock()
		close(release)
		<-done
		if gets != 2 {
			t.Fatalf("expected a Redis GET for the new revision; got %d total", gets)
		}
	})
}

func TestStatusResponseRedisDeadlineDoesNotSlide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := statusFixture(1)
		m.refreshMax = time.Second
		station := m.cache[m.devices[0]]
		station.QueriedAt -= 1000
		m.cache[station.ID] = station
		var stored []byte
		useStatusRedisHook(t, m, func(_ context.Context, cmd redis.Cmder) error {
			if cmd.Name() == "set" {
				stored = cmd.Args()[2].([]byte)
				return nil
			}
			if stored == nil {
				return redis.Nil
			}
			// Deliberately keep serving the value after its server-side expiry.
			cmd.(*redis.StringCmd).SetVal(string(stored))
			return nil
		})
		_, initial := readStatusFixture(t, m, "miss")
		if initial.Summary.Known != 1 {
			t.Fatal("fixture should start fresh")
		}
		expiresAt := m.statusResponses.entry.expiresAt
		clearLocalStatus(m)
		time.Sleep(999 * time.Millisecond)
		readStatusFixture(t, m, "hit")
		if !m.statusResponses.entry.expiresAt.Equal(expiresAt) {
			t.Fatal("L2 hit changed the original L1 deadline")
		}
		time.Sleep(time.Millisecond + time.Nanosecond)
		_, stale := readStatusFixture(t, m, "miss")
		if !stale.Stations[0].Stale || stale.Summary.Known != 0 {
			t.Fatal("expired Redis bytes were reused")
		}
	})
}

func BenchmarkStatusResponse(b *testing.B) {
	ctx := context.Background()
	for _, n := range []int{7, 100} {
		b.Run(fmt.Sprintf("devices=%d", n), func(b *testing.B) {
			b.Run("snapshot+marshal", func(b *testing.B) {
				m := statusFixture(n)
				b.ReportAllocs()
				for b.Loop() {
					if _, err := json.Marshal(m.Snapshot(ctx)); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("local-hit", func(b *testing.B) {
				m := statusFixture(n)
				if _, _, err := m.StatusResponse(ctx); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, _, err := m.StatusResponse(ctx); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
