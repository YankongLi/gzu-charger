package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/redis/go-redis/v9"
)

// A process-specific namespace isolates settings reloads and staging data.
type statusCache struct {
	client     *redis.Client
	prefix     string
	retryAfter atomic.Int64
}

func (m *Monitor) openStatusCache() (func(), error) {
	raw := os.Getenv("CHARGER_REDIS_URL")
	if raw == "" {
		return func() {}, nil
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		return nil, errors.New("CHARGER_REDIS_URL 格式错误")
	}
	opts.MaxRetries = -1
	opts.DialerRetries = 1
	opts.DialTimeout = 150 * time.Millisecond
	opts.ReadTimeout = 150 * time.Millisecond
	opts.WriteTimeout = 150 * time.Millisecond
	opts.PoolTimeout = 150 * time.Millisecond
	opts.ContextTimeoutEnabled = true
	cache := &statusCache{client: redis.NewClient(opts), prefix: "gzu:status:v2:" + rand.Text()}
	m.redisCache = cache
	return func() { cache.client.Close() }, nil
}

func (s *statusCache) backoff() {
	now := time.Now()
	if s.retryAfter.Swap(now.Add(5*time.Second).UnixMilli()) <= now.UnixMilli() {
		log.Print("Redis 暂不可用，状态查询已回退本机缓存")
	}
}

func (s *statusCache) key(g statusGeneration) string {
	return fmt.Sprintf("%s:%d:%d:%d:%d:%d:%d:%t:%s", s.prefix, g.revision, g.groupVersion, g.lastCollectedAt, g.nextRefreshAt, g.refreshMin, g.refreshMax, g.collecting, g.auth)
}

func (m *Monitor) statusKey() string {
	return m.redisCache.key(m.statusGeneration())
}

const statusRedisBudget = 200 * time.Millisecond

func (m *Monitor) loadStatusResponse(g statusGeneration) (encodedStatus, string, error) {
	cache := m.redisCache
	if cache == nil || time.Now().UnixMilli() < cache.retryAfter.Load() {
		entry, err := m.encodeStatus(g)
		return entry, "memory", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), statusRedisBudget)
	defer cancel()
	key := cache.key(g)
	blob, err := cache.client.Get(ctx, key).Bytes()
	if err != nil && !errors.Is(err, redis.Nil) {
		cache.backoff()
	}
	// Collection, settings, or auth can change while GET is in flight. The
	// leader will retry against the current generation instead of using old data.
	if m.statusGeneration() != g {
		return encodedStatus{}, "", nil
	}
	if err == nil && len(blob) > 8 {
		expiresAt := time.Unix(0, int64(binary.BigEndian.Uint64(blob[:8])))
		if now := time.Now(); now.Before(expiresAt) && expiresAt.Sub(now) <= maxStatusResponseAge {
			return encodedStatus{raw: blob[8:], expiresAt: expiresAt}, "hit", nil
		}
	}

	entry, encodeErr := m.encodeStatus(g)
	if encodeErr != nil || (err != nil && !errors.Is(err, redis.Nil)) {
		return entry, "memory", encodeErr
	}
	if time.Until(entry.expiresAt) >= time.Millisecond && m.statusGeneration() == g {
		// Keep the original deadline inside the value as well as in Redis. A
		// late GET or an L1 refill must not slide that deadline forward.
		value := binary.BigEndian.AppendUint64(make([]byte, 0, 8+len(entry.raw)), uint64(entry.expiresAt.UnixNano()))
		value = append(value, entry.raw...)
		if err := cache.client.Do(ctx, "SET", key, value, "PXAT", entry.expiresAt.UnixMilli()).Err(); err != nil {
			cache.backoff()
			return entry, "memory", nil
		}
	}
	return entry, "miss", nil
}

func (m *Monitor) serveStatus(c *echo.Context) error {
	if c.Request().Header.Get("X-Local-Query") != "1" {
		return c.String(403, "请从查询页面访问\n")
	}
	raw, source, err := m.statusResponse(c.Request().Context())
	if err != nil {
		return err
	}
	c.Response().Header().Set("X-Status-Cache", source)
	return c.JSONBlob(200, raw)
}
