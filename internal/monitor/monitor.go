// Package monitor owns the upstream polling loop and in-memory status cache.
package monitor

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync"
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
)

const Upstream = "http://user.chargebox.ancharge.com"

type Monitor struct {
	sessions        []sessionSlot
	roundStart      int
	roundTimeout    time.Duration
	gate            collectionGate
	redisCache      *statusCache
	statusResponses statusResponseCache
	statusRevision  uint64 // under mu; advance whenever a new snapshot view is published
	groupVersion    uint64
	stats           *sql.DB
	mu              sync.Mutex // Cache only: never held during upstream I/O.
	collectMu       sync.Mutex // Single owner for upstream client, jar, and collection cycles.
	client          *http.Client
	base            *url.URL
	devices         []string
	groups          []config.DeviceGroup
	auth            string
	cache           map[string]status.Station
	refreshMin      time.Duration
	refreshMax      time.Duration
	lastCollectedAt int64
	nextRefreshAt   int64
	collecting      bool
	collection      collectionProgress
	readyMinPercent int
}

func newMonitor(baseURL, cookie string, devices []string, backups ...string) (*Monitor, error) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, errors.New("设备服务地址不正确")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Jar: jar, Timeout: 12 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	m := &Monitor{client: client, base: base, devices: append([]string(nil), devices...), auth: "unconfigured", cache: make(map[string]status.Station), refreshMin: time.Minute, refreshMax: 2 * time.Minute, roundTimeout: config.DefaultRoundTimeoutSeconds * time.Second,
		groups: []config.DeviceGroup{{Name: "我的充电点", DeviceIDs: append([]string(nil), devices...)}}}
	if len(backups) > 2 {
		return nil, errors.New("除第一组外最多再配置两组 Cookie")
	}
	var extra [2]string
	copy(extra[:], backups)
	if err := config.ValidateCookies(cookie, extra); err != nil {
		return nil, err
	}
	for i, raw := range []string{cookie, extra[0], extra[1]} {
		if raw == "" {
			continue
		}
		value, _ := config.SessionID(raw)
		m.sessions = append(m.sessions, m.newSlot(i+1, value))
		m.collection.configured[i] = true
	}
	if len(m.sessions) > 0 {
		m.client = m.sessions[0].client
		m.auth = "configured"
	}
	return m, nil
}

// New builds a monitor without starting a polling loop.
func New(baseURL string, cfg config.Config) (*Monitor, error) {
	m, err := newMonitor(baseURL, cfg.Cookie, cfg.Devices, cfg.BackupCookies[:]...)
	if err != nil {
		return nil, err
	}
	if cfg.Groups != nil {
		m.groups = cfg.Groups
	}
	if cfg.RefreshMinSeconds > 0 {
		m.refreshMin = time.Duration(cfg.RefreshMinSeconds) * time.Second
	}
	if cfg.RefreshMaxSeconds > 0 {
		m.refreshMax = time.Duration(cfg.RefreshMaxSeconds) * time.Second
	}
	if cfg.RoundTimeoutSeconds > 0 {
		m.roundTimeout = time.Duration(cfg.RoundTimeoutSeconds) * time.Second
	}
	m.readyMinPercent = cfg.ReadyMinPercent
	return m, nil
}

// AttachStore is called once before the monitor or its collector is published.
func (m *Monitor) AttachStore(db *sql.DB) { m.stats = db }
