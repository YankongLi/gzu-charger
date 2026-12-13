package monitor

import (
	"context"
	"log"
	"net/http/cookiejar"
	"sync"
	"time"

	"gzu-charge-monitor/internal/status"
)

func (m *Monitor) collectSessions(ctx context.Context, admission *roundAdmission) (map[string]status.Station, [3]slotObservation) {
	results := make(map[string]status.Station, len(m.devices))
	var outcomes [3]slotObservation
	if len(m.sessions) == 0 {
		return results, outcomes
	}
	pending := m.devices
	start := m.roundStart
	nextStart := (start + 1) % len(m.sessions)
	for len(pending) > 0 && len(m.sessions) > 0 && admission.admit(ctx) {
		type batch struct {
			devices   []string
			completed []status.Station
			expired   bool
		}
		batches := make([]batch, len(m.sessions))
		for i, id := range pending {
			index := (start + i) % len(batches)
			batches[index].devices = append(batches[index].devices, id)
		}
		var workers sync.WaitGroup
		for i, slot := range m.sessions {
			b := &batches[i]
			if len(b.devices) == 0 {
				continue
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				for _, id := range b.devices {
					if !admission.admit(ctx) {
						return
					}
					station := m.fetch(ctx, admission, slot, id)
					outcomes[slot.number-1].record(station)
					if station.State == "expired" {
						b.expired = true
						slot.client.Jar, _ = cookiejar.New(nil)
						log.Printf("平台会话 %d 已停用：%s", slot.number, station.Issue)
						return
					}
					b.completed = append(b.completed, station)
				}
			}()
		}
		workers.Wait()
		pending = nil
		var usable []sessionSlot
		for i, b := range batches {
			for _, station := range b.completed {
				results[station.ID] = station
			}
			if b.expired {
				pending = append(pending, b.devices[len(b.completed):]...)
			} else {
				usable = append(usable, m.sessions[i])
			}
		}
		m.sessions = usable
		start = 0
	}
	if !admission.limited {
		m.roundStart = nextStart
	}
	var reason status.FailureReason
	switch {
	case admission.limited:
		reason = status.RateLimitCooldown
	case context.Cause(ctx) == errRoundBudget:
		reason = status.BudgetExhausted
	}
	if reason != "" {
		for _, id := range m.devices {
			if _, ok := results[id]; !ok {
				results[id] = status.Station{ID: id, State: "deferred", Message: "本轮暂未查询，当前状态未知", FailureReason: reason}
			}
		}
	}
	return results, outcomes
}

// collect publishes a complete batch atomically; cached reads stay fast during I/O.
func (m *Monitor) collect(ctx context.Context) status.Snapshot {
	snapshot, _ := m.collectRound(ctx)
	return snapshot
}

// The second return value indicates whether background should persist the result.
func (m *Monitor) collectRound(ctx context.Context) (status.Snapshot, bool) {
	m.collectMu.Lock()
	defer m.collectMu.Unlock()
	m.mu.Lock()
	if ctx.Err() != nil || m.auth == "expired" || m.auth == "unconfigured" || time.Now().Before(m.gate.deadline()) {
		snapshot := m.snapshotLocked(time.Now())
		m.mu.Unlock()
		return snapshot, ctx.Err() == nil && snapshot.AuthState == "expired"
	}
	m.collecting = true
	m.nextRefreshAt = 0
	m.statusRevision++
	m.mu.Unlock()
	roundCtx, cancel := context.WithTimeoutCause(ctx, m.roundTimeout, errRoundBudget)
	defer cancel()
	admission := roundAdmission{gate: &m.gate}
	results, outcomes := m.collectSessions(roundCtx, &admission)
	expired := len(m.sessions) == 0
	known := 0
	for _, result := range results {
		if result.State == "ok" {
			known++
		}
	}
	m.mu.Lock()
	m.collecting = false
	for i, o := range outcomes {
		// Keep definitive expiry even if the batch was canceled by a reload.
		if o.expired || (ctx.Err() == nil && (o.accepted > 0 || o.failed > 0)) {
			m.collection.slots[i] = o
		}
	}
	completedAt := time.Now().UnixMilli()
	if expired {
		m.auth = "expired"
		m.cache = make(map[string]status.Station)
	}
	publish := ctx.Err() == nil
	if publish {
		m.collection.last = completedAt
		m.lastCollectedAt = completedAt
		if !expired {
			for id, result := range results {
				results[id] = withDiagnostics(result, m.cache[id])
			}
			m.cache = results
			if known > 0 {
				m.auth = "valid"
			}
		}
		// A fully healthy round resets the fallback; partial rounds do not.
		if !admission.limited && known > 0 && known == len(m.devices) {
			m.gate.mu.Lock()
			m.gate.streak = 0
			m.gate.mu.Unlock()
		}
	}
	m.statusRevision++
	m.mu.Unlock()
	return m.Snapshot(ctx), publish
}
