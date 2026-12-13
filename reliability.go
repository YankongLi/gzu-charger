package main

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// failureReason is a machine-readable counterpart to the fixed operator-facing
// collectionIssue. Neither upstream codes nor messages are copied verbatim.
type failureReason string

const (
	unknownFailure    failureReason   = "unknown"
	rateLimitCooldown failureReason   = "rate_limit_cooldown"
	budgetExhausted   failureReason   = "budget_exhausted"
	issueRoundTimeout collectionIssue = "设备查询达到本轮采集时限"
)

var failureReasons = map[collectionIssue]failureReason{
	issueOffline:      "equipment_offline",
	issueDevice:       "device_unavailable",
	issueNetwork:      "network_error",
	issue403:          "http_forbidden",
	issue429:          "rate_limited",
	issueRoundTimeout: "round_timeout",
	issueHTTP:         "http_error",
	issuePayload:      "invalid_payload",
	issue401:          "http_unauthorized",
	issueToken:        "invalid_token",
	issueSecure:       "secure_session_required",
	issueRemoved:      "session_removed",
}

func (r failureReason) allowed() bool {
	if r == unknownFailure || r == rateLimitCooldown || r == budgetExhausted {
		return true
	}
	for _, reason := range failureReasons {
		if r == reason {
			return true
		}
	}
	return false
}

// Merge diagnostics, never the previous observation's availability. A failed
// attempt is not evidence about the device's current ports, even during its TTL.
func withDiagnostics(next, previous Station) Station {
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
	next.FailureReason = failureReasons[next.issue]
	if next.FailureReason == "" {
		next.FailureReason = unknownFailure
	}
	return next
}

// stationFreshUntil is shared with the response cache. A zero deadline means no
// usable observation. The interval is half-open: at the deadline the result is stale.
func stationFreshUntil(s Station, refreshMax time.Duration) time.Time {
	if s.State != "ok" || s.QueriedAt <= 0 || s.Total == nil || s.Free == nil {
		return time.Time{}
	}
	return time.UnixMilli(s.QueriedAt).Add(2 * refreshMax)
}

func stationFresh(s Station, now time.Time, refreshMax time.Duration) bool {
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

const defaultReadyMinPercent = 80

func loadReadyMinPercent(getenv func(string) string) (int, error) {
	raw := strings.TrimSpace(getenv("CHARGER_READY_MIN_PERCENT"))
	if raw == "" {
		return defaultReadyMinPercent, nil
	}
	percent, err := strconv.Atoi(raw)
	if err != nil || percent < 1 || percent > 100 {
		return 0, errors.New("CHARGER_READY_MIN_PERCENT 必须为 1 至 100 的整数")
	}
	return percent, nil
}

type readiness struct {
	State           string `json:"state"`
	Auth            string `json:"auth"`
	Fresh           int    `json:"fresh_devices"`
	Unknown         int    `json:"unknown_devices"`
	Total           int    `json:"total_devices"`
	MinPercent      int    `json:"min_percent"`
	LastCollectedAt int64  `json:"last_collected_at"`
}

func (m *Monitor) readinessLocked(now time.Time) readiness {
	coverage := m.coverageLocked(now)
	minPercent := m.readyMinPercent
	if minPercent == 0 {
		minPercent = defaultReadyMinPercent
	}
	v := readiness{Auth: m.auth, Fresh: coverage.fresh, Unknown: coverage.total - coverage.fresh,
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
