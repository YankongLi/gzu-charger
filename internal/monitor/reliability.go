package monitor

import (
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
)

// Merge diagnostics, never the previous observation's availability. A failed
// attempt is not evidence about the device's current ports, even during its TTL.
func withDiagnostics(next, previous status.Station) status.Station {
	if next.State == "ok" {
		next.LastSuccessAt = next.QueriedAt
		next.ConsecutiveFailures, next.FailureReason = 0, ""
		return next
	}
	next.LastSuccessAt = previous.LastSuccessAt
	if next.LastSuccessAt == 0 && previous.State == "ok" {
		next.LastSuccessAt = previous.QueriedAt
	}
	next.ConsecutiveFailures = previous.ConsecutiveFailures
	if next.State == "deferred" {
		return next
	}
	if next.ConsecutiveFailures < ^uint64(0) {
		next.ConsecutiveFailures++
	}
	next.FailureReason = next.Issue.Reason()
	if next.FailureReason == "" {
		next.FailureReason = status.UnknownFailure
	}
	return next
}

// stationFreshUntil is shared with the response cache. A zero deadline means no
// usable observation. The interval is half-open: at the deadline the result is stale.
func stationFreshUntil(s status.Station, refreshMax time.Duration) time.Time {
	if s.State != "ok" || s.QueriedAt <= 0 || s.Total == nil || s.Free == nil {
		return time.Time{}
	}
	return time.UnixMilli(s.QueriedAt).Add(2 * refreshMax)
}

func stationFresh(s status.Station, now time.Time, refreshMax time.Duration) bool {
	until := stationFreshUntil(s, refreshMax)
	return !until.IsZero() && now.Before(until)
}

type deviceCoverage struct {
	total, fresh, stale int
}

// coverageLocked is a read of the same observations and deadlines as snapshotLocked.
func (m *Monitor) coverageLocked(now time.Time) deviceCoverage {
	var coverage deviceCoverage
	seen := make(map[string]struct{}, len(m.devices))
	for _, id := range m.devices {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		coverage.total++
		if m.auth == "expired" || m.auth == "unconfigured" {
			continue
		}
		station := m.cache[id]
		if stationFresh(station, now, m.refreshMax) {
			coverage.fresh++
		} else if station.State == "ok" {
			coverage.stale++
		}
	}
	return coverage
}

func (m *Monitor) Ready() status.Readiness {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readinessLocked(time.Now())
}
func (m *Monitor) readinessLocked(now time.Time) status.Readiness {
	coverage := m.coverageLocked(now)
	minPercent := m.readyMinPercent
	if minPercent == 0 {
		minPercent = config.DefaultReadyMinPercent
	}
	v := status.Readiness{Auth: m.auth, Fresh: coverage.fresh, Unknown: coverage.total - coverage.fresh,
		Total: coverage.total, MinPercent: minPercent, LastCollectedAt: m.lastCollectedAt}
	switch {
	case m.auth == "unconfigured" || m.auth == "expired":
		v.State = m.auth
	case v.Total == 0:
		v.State = "no_devices"
	case v.Fresh > 0 && v.Fresh*100 >= v.MinPercent*v.Total:
		v.State = "ready"
	case v.Fresh > 0:
		v.State = "partial"
	case coverage.stale > 0:
		v.State = "stale"
	case m.lastCollectedAt != 0:
		v.State = "failed"
	default:
		v.State = "pending"
	}
	return v
}
