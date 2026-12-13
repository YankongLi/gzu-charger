package monitor

import (
	"context"
	"encoding/json"
	"time"
)

const maxStatusResponseAge = 30 * time.Second

// The revision catches publications even when timestamps repeat. The tuple
// also covers the snapshot metadata itself (including startup configuration).
type statusGeneration struct {
	revision, groupVersion         uint64
	lastCollectedAt, nextRefreshAt int64
	refreshMin, refreshMax         time.Duration
	auth                           string
	collecting                     bool
}

func (m *Monitor) statusGenerationLocked() statusGeneration {
	return statusGeneration{
		revision: m.statusRevision, groupVersion: m.groupVersion,
		lastCollectedAt: m.lastCollectedAt, nextRefreshAt: m.nextRefreshAt,
		refreshMin: m.refreshMin, refreshMax: m.refreshMax,
		auth: m.auth, collecting: m.collecting,
	}
}

func (m *Monitor) statusGeneration() statusGeneration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusGenerationLocked()
}

type encodedStatus struct {
	raw       []byte // Immutable after encoding or reading from Redis.
	expiresAt time.Time
}

// All fields are protected by Monitor.mu. One entry and one in-flight fill per
// monitor bound memory and Redis work even across rapid generation changes.
type statusResponseCache struct {
	key    statusGeneration
	entry  encodedStatus
	flight chan struct{}
}

func (m *Monitor) StatusResponse(ctx context.Context) ([]byte, string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		m.mu.Lock()
		key := m.statusGenerationLocked()
		cache := &m.statusResponses
		if cache.key == key && time.Now().Before(cache.entry.expiresAt) {
			raw := cache.entry.raw
			m.mu.Unlock()
			return raw, "local-hit", nil
		}
		if done := cache.flight; done != nil {
			m.mu.Unlock()
			select {
			case <-done:
				continue // Recheck generation and expiry, including for waiters.
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
		}
		cache.flight = make(chan struct{})
		m.mu.Unlock()

		// The leader runs inline. Only the optional Redis I/O has an independent,
		// bounded deadline so that one request's cancellation cannot spoil a fill.
		entry, source, err := m.loadStatusResponse(key)
		m.mu.Lock()
		valid := err == nil && m.statusGenerationLocked() == key && time.Now().Before(entry.expiresAt)
		if valid {
			cache.key, cache.entry = key, entry
		}
		close(cache.flight)
		cache.flight = nil
		m.mu.Unlock()
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if err != nil {
			return nil, "", err
		}
		if valid {
			return entry.raw, source, nil
		}
	}
}

func (m *Monitor) encodeStatus(key statusGeneration) (encodedStatus, error) {
	started := time.Now()
	snap := m.Snapshot(context.Background())
	expiresAt := started.Add(maxStatusResponseAge)
	for _, device := range snap.Stations {
		if device.State == "ok" && !device.Stale {
			if expiry := stationFreshUntil(device, key.refreshMax); !expiry.IsZero() && expiry.Before(expiresAt) {
				expiresAt = expiry
			}
		}
	}
	raw, err := json.Marshal(snap)
	return encodedStatus{raw: raw, expiresAt: expiresAt}, err
}
