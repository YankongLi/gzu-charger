package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync"
	"time"
)

type DeviceGroup struct {
	Name      string   `yaml:"name" json:"name"`
	DeviceIDs []string `yaml:"device_ids" json:"device_ids"`
}
type Port struct {
	Number int    `json:"number"`
	Status int    `json:"status"`
	Label  string `json:"label"`
}
type Station struct {
	ID                  string        `json:"id"`
	Name                string        `json:"name,omitempty"`
	State               string        `json:"state"`
	Message             string        `json:"message,omitempty"`
	Total               *int          `json:"total,omitempty"`
	Free                *int          `json:"free,omitempty"`
	Ports               []Port        `json:"ports,omitempty"`
	QueriedAt           int64         `json:"queried_at,omitempty"`
	LastSuccessAt       int64         `json:"last_success_at,omitempty"`
	ConsecutiveFailures uint64        `json:"consecutive_failures"`
	FailureReason       failureReason `json:"failure_reason,omitempty"`
	Cached              bool          `json:"cached"`
	Stale               bool          `json:"stale"`
	issue               collectionIssue
}
type GroupSnapshot struct {
	Name           string    `json:"name"`
	Stations       []Station `json:"stations"`
	Free           int       `json:"free"`
	Total          int       `json:"total"`
	KnownDevices   int       `json:"known_devices"`
	UnknownDevices int       `json:"unknown_devices"`
}
type Snapshot struct {
	Summary           CampusSummary   `json:"summary"`
	Stations          []Station       `json:"stations"`
	Groups            []GroupSnapshot `json:"groups"`
	AuthState         string          `json:"auth_state"`
	RefreshMinSeconds int             `json:"refresh_min_seconds"`
	RefreshMaxSeconds int             `json:"refresh_max_seconds"`
	LastCollectedAt   int64           `json:"last_collected_at,omitempty"`
	NextRefreshAt     int64           `json:"next_refresh_at,omitempty"`
	Collecting        bool            `json:"collecting"`
}
type Monitor struct {
	sessions        []sessionSlot
	roundStart      int
	roundTimeout    time.Duration
	gate            collectionGate
	redisCache      *statusCache
	statusResponses statusResponseCache
	statusRevision  uint64 // under mu; advance whenever a new snapshot view is published
	groupVersion    uint64
	places          map[string]Place
	stats           *sql.DB
	mu              sync.Mutex // Cache only: never held during upstream I/O.
	collectMu       sync.Mutex // Single owner for upstream client, jar, and collection cycles.
	client          *http.Client
	base            *url.URL
	devices         []string
	groups          []DeviceGroup
	auth            string
	cache           map[string]Station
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
	m := &Monitor{client: client, base: base, devices: append([]string(nil), devices...), auth: "unconfigured", cache: make(map[string]Station), refreshMin: time.Minute, refreshMax: 2 * time.Minute, roundTimeout: defaultRoundTimeoutSeconds * time.Second,
		groups: []DeviceGroup{{Name: "我的充电点", DeviceIDs: append([]string(nil), devices...)}}}
	if len(backups) > 2 {
		return nil, errors.New("除第一组外最多再配置两组 Cookie")
	}
	var extra [2]string
	copy(extra[:], backups)
	if err := validateCookies(cookie, extra); err != nil {
		return nil, err
	}
	for i, raw := range []string{cookie, extra[0], extra[1]} {
		if raw == "" {
			continue
		}
		value, _ := sessionID(raw)
		m.sessions = append(m.sessions, m.newSlot(i+1, value))
		m.collection.configured[i] = true
	}
	if len(m.sessions) > 0 {
		m.client = m.sessions[0].client
		m.auth = "configured"
	}
	return m, nil
}

type sessionSlot struct {
	number int
	client *http.Client
}

func (m *Monitor) newSlot(number int, value string) sessionSlot {
	client := *m.client
	client.Jar, _ = cookiejar.New(nil)
	client.Jar.SetCookies(m.base, []*http.Cookie{{Name: "PHPSESSID", Value: value, Path: "/", HttpOnly: true}})
	return sessionSlot{number, &client}
}
func validateCookies(primary string, backups [2]string) error {
	seen := make(map[string]bool)
	for _, raw := range []string{primary, backups[0], backups[1]} {
		if raw == "" {
			continue
		}
		id, err := sessionID(raw)
		if err != nil {
			return err
		}
		if seen[id] {
			return errors.New("不同槽位不能使用相同的平台会话")
		}
		seen[id] = true
	}
	return nil
}

func summarize(raw []byte, id string) (Station, error) {
	result := Station{ID: id}
	var payload struct {
		Code json.RawMessage `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return result, errors.New("响应格式错误")
	}
	var code string
	if json.Unmarshal(payload.Code, &code) == nil {
		switch code {
		case "INVALID_TOKEN":
			result.issue = issueToken
			result.State, result.Message = "expired", "登录已失效，请管理员更新启动配置并重启服务"
			return result, nil
		case "EQUIPMENT_OFFLINE":
			result.issue = issueOffline
			result.FailureReason = failureReasons[issueOffline]
			result.State, result.Message = "error", "设备离线"
			return result, nil
		}
	}
	if string(payload.Code) != "1" {
		result.issue = issueDevice
		result.FailureReason = failureReasons[issueDevice]
		result.State, result.Message = "error", "设备暂不可查询，可能离线或没有权限"
		return result, nil
	}
	var d struct {
		EquipmentNum  string `json:"equipment_num"`
		EquipmentName string `json:"equipment_name"`
		PortCount     int    `json:"port_count"`
		PortStatus    []*int `json:"port_status"`
	}
	if err := json.Unmarshal(payload.Data, &d); err != nil {
		return result, errors.New("响应格式错误")
	}
	if d.EquipmentNum != id || d.PortCount < 1 || d.PortCount > 200 || len(d.PortStatus) != d.PortCount {
		return result, errors.New("设备编号或端口数据不完整")
	}
	free := 0
	for i, state := range d.PortStatus {
		if state == nil {
			return result, errors.New("缺失端口状态")
		}
		label, ok := labels[*state]
		if !ok {
			return result, errors.New("未知端口状态")
		}
		if *state == 0 {
			free++
		}
		result.Ports = append(result.Ports, Port{Number: i + 1, Status: *state, Label: label})
	}
	result.Name, result.State = d.EquipmentName, "ok"
	result.Total, result.Free = &d.PortCount, &free
	result.QueriedAt = time.Now().UnixMilli()
	result.LastSuccessAt = result.QueriedAt
	return result, nil
}

// fetch is only called by collect; no HTTP handler calls this method.
func (m *Monitor) fetch(ctx context.Context, admission *roundAdmission, slot sessionSlot, id string) Station {
	client := slot.client
	failure := Station{ID: id, State: "error", Message: "最近一次采集失败，当前状态未知", issue: issueNetwork}
	target := *m.base
	target.Path = queryPath
	target.RawQuery = url.Values{"equipment_num": {id}}.Encode()
	target.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return failure
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", m.base.String()+"/bike/")
	before := effectiveSession(client.Jar.Cookies(&target))
	resp, err := client.Do(req)
	if err != nil {
		if isRoundTimeout(ctx, err) {
			failure.issue = issueRoundTimeout
		}
		return failure
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return Station{ID: id, State: "expired", Message: "登录失效，请管理员更新配置并重启", issue: issue401}
	}
	if resp.StatusCode != http.StatusOK {
		failure.issue = issueHTTP
		switch resp.StatusCode {
		case http.StatusForbidden:
			failure.issue = issue403
		case http.StatusTooManyRequests:
			failure.issue = issue429
			admission.throttle(resp.Header.Get("Retry-After"), time.Now())
		}
		return failure
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512001))
	if err != nil || len(raw) > 512000 {
		failure.issue = issuePayload
		if isRoundTimeout(ctx, err) {
			failure.issue = issueRoundTimeout
		}
		return failure
	}
	result, err := summarize(raw, id)
	if err != nil {
		failure.issue = issuePayload
		return failure
	}
	if result.State == "ok" {
		for _, c := range resp.Cookies() {
			if c.Name == "PHPSESSID" && c.Secure && target.Scheme == "http" {
				return Station{ID: id, State: "expired", Message: "会话要求安全连接，请管理员检查配置", issue: issueSecure}
			}
		}
		after := effectiveSession(client.Jar.Cookies(&target))
		if after == "" {
			return Station{ID: id, State: "expired", Message: "服务器已删除会话，请更新配置并重启", issue: issueRemoved}
		}
		if m.stats != nil {
			if err := observeSession(ctx, m.stats, slot.number, before, after, resp.Cookies(), result.QueriedAt); err != nil && ctx.Err() == nil {
				log.Printf("Cookie %d 的轮换观测未能写入", slot.number)
			}
		}
	}
	return result
}

// One worker per configured session. A worker's jar is private, and its
// requests are sequential so upstream session renewal cannot race.
func (m *Monitor) collectSessions(ctx context.Context, admission *roundAdmission) (map[string]Station, [3]slotObservation) {
	results := make(map[string]Station, len(m.devices))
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
			completed []Station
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
						log.Printf("平台会话 %d 已停用：%s", slot.number, station.issue)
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
	var reason failureReason
	switch {
	case admission.limited:
		reason = rateLimitCooldown
	case context.Cause(ctx) == errRoundBudget:
		reason = budgetExhausted
	}
	if reason != "" {
		for _, id := range m.devices {
			if _, ok := results[id]; !ok {
				results[id] = Station{ID: id, State: "deferred", Message: "本轮暂未查询，当前状态未知", FailureReason: reason}
			}
		}
	}
	return results, outcomes
}

// collect publishes a complete batch atomically; cached reads stay fast during I/O.
func (m *Monitor) collect(ctx context.Context) Snapshot {
	snapshot, _ := m.collectRound(ctx)
	return snapshot
}

// The second return value indicates whether background should persist the result.
func (m *Monitor) collectRound(ctx context.Context) (Snapshot, bool) {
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
		m.cache = make(map[string]Station)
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
	return m.snapshot(ctx), publish
}

// snapshot only copies memory. No cache miss, stale entry, or request can trigger I/O.
func (m *Monitor) snapshot(_ context.Context) Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(time.Now())
}

func (m *Monitor) snapshotLocked(now time.Time) Snapshot {
	result := Snapshot{AuthState: m.auth, RefreshMinSeconds: int(m.refreshMin.Seconds()), RefreshMaxSeconds: int(m.refreshMax.Seconds()), LastCollectedAt: m.lastCollectedAt, NextRefreshAt: m.nextRefreshAt, Collecting: m.collecting, Stations: make([]Station, 0, len(m.devices)), Groups: make([]GroupSnapshot, 0, len(m.groups))}
	byID := make(map[string]Station, len(m.devices))
	for _, id := range m.devices {
		if _, exists := byID[id]; exists {
			continue
		}
		station := Station{ID: id, State: "pending", Message: "等待后台首次采集", Cached: true}
		if m.auth == "unconfigured" {
			station.State = "unconfigured"
			station.Message = "等待管理员填写config.yaml并重启"
		} else if m.auth == "expired" {
			station.State = "expired"
			station.Message = "登录失效，等待管理员更新配置并重启"
		} else if cached, ok := m.cache[id]; ok {
			station = cached
			station.Cached = true
			station.Stale = station.State == "ok" && !stationFresh(station, now, m.refreshMax)
		}
		byID[id] = station
		result.Stations = append(result.Stations, station)
		result.Summary.add(station)
	}
	for _, group := range m.groups {
		view := GroupSnapshot{Name: group.Name, Stations: make([]Station, 0, len(group.DeviceIDs))}
		for _, id := range group.DeviceIDs {
			station, ok := byID[id]
			if !ok {
				continue
			}
			view.Stations = append(view.Stations, station)
			if station.State == "ok" && !station.Stale && station.Free != nil && station.Total != nil {
				view.KnownDevices++
				view.Free += *station.Free
				view.Total += *station.Total
			} else {
				view.UnknownDevices++
			}
		}
		result.Groups = append(result.Groups, view)
	}
	return result
}
