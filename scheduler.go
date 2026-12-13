package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultRoundTimeoutSeconds = 30

var errRoundBudget = errors.New("collection round budget exhausted")

func isRoundTimeout(ctx context.Context, err error) bool {
	// net/http may return the timeout cause itself, wrapped by *url.Error.
	return errors.Is(err, errRoundBudget) ||
		(context.Cause(ctx) == errRoundBudget && errors.Is(err, context.DeadlineExceeded))
}

func loadRoundTimeoutSeconds(getenv func(string) string) (int, error) {
	raw := strings.TrimSpace(getenv("CHARGER_ROUND_TIMEOUT_SECONDS"))
	if raw == "" {
		return defaultRoundTimeoutSeconds, nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 1 || seconds > 3600 {
		return 0, errors.New("CHARGER_ROUND_TIMEOUT_SECONDS 必须为 1 至 3600 的整数")
	}
	return seconds, nil
}

// The gate stays on the monitor when its collector is canceled and restarted.
// Its mutex linearizes request admission and observation of 429 headers.
type collectionGate struct {
	mu     sync.Mutex
	until  time.Time
	streak int // consecutive limited rounds, saturated once backoff is capped
}

type roundAdmission struct {
	gate    *collectionGate
	limited bool // written under gate.mu; read after worker join or under gate.mu
}

func (g *collectionGate) deadline() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.until
}

func (r *roundAdmission) admit(ctx context.Context) bool {
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	return !r.limited && ctx.Err() == nil
}

func (r *roundAdmission) throttle(retryAfter string, now time.Time) {
	g := r.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	if !r.limited {
		r.limited = true
		if g.streak < 5 {
			g.streak++
		}
	}
	until, ok := retryAfterDeadline(retryAfter, now)
	if !ok {
		base, maxDelay := backoffBounds(g.streak)
		until = now.Add(randomInterval(base, maxDelay))
	}
	if until.After(g.until) {
		g.until = until
	}
}

// Fallback is 1, 2, 4, 8, then 12 minutes, with up to 25% added jitter.
// Cap the base below the final ceiling to retain jitter at the cap.
func backoffBounds(streak int) (time.Duration, time.Duration) {
	base := time.Minute * (1 << (min(max(streak, 1), 5) - 1))
	base = min(base, 12*time.Minute)
	return base, base + base/4
}

func retryAfterDeadline(raw string, now time.Time) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if strings.IndexFunc(raw, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		const maxDelay = time.Duration(1<<63 - 1)
		seconds, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || seconds > uint64(maxDelay/time.Second) {
			return now.Add(maxDelay), true
		}
		return now.Add(time.Duration(seconds) * time.Second), true
	}
	date, err := http.ParseTime(raw)
	if err != nil {
		return time.Time{}, false
	}
	if date.Before(now) {
		return now, true
	}
	return date, true
}
