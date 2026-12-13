package monitor

import (
	"context"
	"log"
	"sync"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
)

// Collector owns the lifetime of the single upstream polling loop.
type Collector struct {
	mu         sync.Mutex
	ctx        context.Context
	monitor    *Monitor
	configured [3]string
	cancel     context.CancelFunc
	done       chan struct{}
	closed     bool
}

func NewCollector(ctx context.Context, m *Monitor, cfg config.Config) *Collector {
	c := &Collector{ctx: ctx, monitor: m, configured: [3]string{cfg.Cookie, cfg.BackupCookies[0], cfg.BackupCookies[1]}}
	c.start()
	return c
}
func (c *Collector) start() {
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	c.cancel, c.done = cancel, done
	go func() {
		defer close(done)
		m := c.monitor
		if m.background(ctx, m.refreshMin, m.refreshMax) == "expired" {
			log.Print("所有平台会话均已失效，请在运营后台更换")
		}
	}()
}
func (c *Collector) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.cancel()
	<-c.done
	c.monitor.client.CloseIdleConnections()
}

// Apply only receives validated settings after the atomic disk write.
func (c *Collector) Apply(groups []config.DeviceGroup, ids []string, primary string, backups [2]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.cancel()
	<-c.done
	m := c.monitor
	next := [3]string{primary, backups[0], backups[1]}
	previous := c.configured
	var sessions []sessionSlot
	configured := false
	for i, raw := range next {
		if raw == "" {
			continue
		}
		configured = true
		id, _ := config.SessionID(raw)
		prev, _ := config.SessionID(c.configured[i])
		if id != prev {
			sessions = append(sessions, m.newSlot(i+1, id))
			continue
		}
		// Preserve rotated cookies and leave already-expired slots disabled.
		for _, s := range m.sessions {
			if s.number == i+1 {
				sessions = append(sessions, s)
				break
			}
		}
	}
	c.configured = next
	m.mu.Lock()
	m.sessions = sessions
	m.collection.last = 0
	for i, raw := range next {
		m.collection.configured[i] = raw != ""
		oldID, _ := config.SessionID(previous[i])
		newID, _ := config.SessionID(raw)
		if raw == "" || oldID != newID || !m.collection.slots[i].expired {
			m.collection.slots[i] = slotObservation{}
		}
	}
	m.roundStart = 0
	m.groups, m.devices = groups, ids
	retained := make(map[string]status.Station, len(ids))
	for _, id := range ids {
		if s, ok := m.cache[id]; ok {
			retained[id] = s
		}
	}
	m.cache = retained
	m.groupVersion++
	m.statusRevision++
	switch {
	case len(sessions) > 0:
		m.auth = "configured"
	case configured:
		m.auth = "expired"
	default:
		m.auth = "unconfigured"
	}
	m.mu.Unlock()
	c.start()
}
