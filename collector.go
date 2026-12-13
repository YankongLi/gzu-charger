package main

import (
	"context"
	"log"
	"sync"
)

// collector owns the lifetime of the single upstream polling loop.
type collector struct {
	mu         sync.Mutex
	ctx        context.Context
	monitor    *Monitor
	configured [3]string
	cancel     context.CancelFunc
	done       chan struct{}
	closed     bool
}

func newCollector(ctx context.Context, m *Monitor, cfg Config) *collector {
	c := &collector{ctx: ctx, monitor: m, configured: [3]string{cfg.Cookie, cfg.BackupCookies[0], cfg.BackupCookies[1]}}
	c.start()
	return c
}
func (c *collector) start() {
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
func (c *collector) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.cancel()
	<-c.done
	c.monitor.client.CloseIdleConnections()
}

// apply only receives validated settings after the atomic disk write.
func (c *collector) apply(groups []DeviceGroup, ids []string, primary string, backups [2]string) {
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
		id, _ := sessionID(raw)
		prev, _ := sessionID(c.configured[i])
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
		oldID, _ := sessionID(previous[i])
		newID, _ := sessionID(raw)
		if raw == "" || oldID != newID || !m.collection.slots[i].expired {
			m.collection.slots[i] = slotObservation{}
		}
	}
	m.roundStart = 0
	m.groups, m.devices = groups, ids
	retained := make(map[string]Station, len(ids))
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
