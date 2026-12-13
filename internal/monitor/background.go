package monitor

import (
	"context"
	"log"
	"math/rand/v2"
	"time"

	"gzu-charge-monitor/internal/store"
)

func randomInterval(minimum, maximum time.Duration) time.Duration {
	if maximum <= minimum {
		return minimum
	}
	return minimum + time.Duration(rand.Int64N(int64(maximum-minimum)+1))
}

// Exactly one collector. Page requests cannot start or advance this schedule.
func (m *Monitor) background(ctx context.Context, minimum, maximum time.Duration) string {
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.nextRefreshAt != 0 {
			m.nextRefreshAt = 0
			m.statusRevision++
		}
	}()
	for {
		if ctx.Err() != nil {
			return "stopped"
		}
		snapshot, persist := m.collectRound(ctx)
		if persist && m.stats != nil && ctx.Err() == nil && snapshot.AuthState != "unconfigured" {
			if err := store.PersistLatest(m.stats, snapshot); err != nil {
				log.Printf("保存最新采集快照失败：%v", err)
			}
			if err := store.SaveHistory(m.stats, snapshot); err != nil {
				log.Printf("保存小时记录失败：%v", err)
			}
		}
		if snapshot.AuthState == "expired" || snapshot.AuthState == "unconfigured" {
			return snapshot.AuthState
		}
		if ctx.Err() != nil {
			return "stopped"
		}
		now := time.Now()
		next := now.Add(randomInterval(minimum, maximum))
		if cooldown := m.gate.deadline(); cooldown.After(next) {
			next = cooldown
		}
		m.mu.Lock()
		m.nextRefreshAt = next.UnixMilli()
		m.statusRevision++
		m.mu.Unlock()
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return "stopped"
		case <-timer.C:
		}
	}
}
