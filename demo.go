package main

import (
	"context"
	"crypto/rand"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The preview runs the production handlers against an isolated, in-memory fixture.
func runStaging() error {
	readyMinPercent, err := loadReadyMinPercent(os.Getenv)
	if err != nil {
		return err
	}
	ids := []string{"10000001", "10000002", "10000003", "10000004"}
	m, err := newMonitor(upstream, "", ids)
	if err != nil {
		return err
	}
	m.readyMinPercent = readyMinPercent
	m.groups = []DeviceGroup{{"烟草学院 · 测试数据", ids[:2]}, {"27栋楼下 · 测试数据", ids[2:3]}, {"空位提醒体验 · 测试数据", ids[3:]}}
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "GZU-Charger", "staging")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if os.Getenv("CHARGER_ADMIN_PASSWORD_FILE") == "" {
		path := filepath.Join(dir, "admin-password.txt")
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			_, err = f.WriteString(rand.Text())
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		} else if !os.IsExist(err) {
			return err
		}
		os.Setenv("CHARGER_ADMIN_PASSWORD_FILE", path)
	}
	cfg := Config{Groups: m.groups, Devices: m.devices}
	settings, err := newAdminConfig(filepath.Join(dir, "charger-settings.json"), &cfg)
	if err != nil {
		return err
	}
	settings.demo = true
	m.groups, m.devices = cfg.Groups, cfg.Devices
	settings.apply = func(groups []DeviceGroup, ids []string, _ string, _ [2]string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.groupVersion++
		m.statusRevision++
		m.groups = groups
		m.devices = ids
	}
	closeCache, err := m.openStatusCache()
	if err != nil {
		return err
	}
	defer closeCache()
	m.auth = "valid"
	round := 0
	seed := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.lastCollectedAt = time.Now().UnixMilli()
		for i, id := range m.devices {
			available := i%4 + 1
			if i == 3 {
				available = round % 2
			}
			total := 10
			s := Station{ID: id, State: "ok", QueriedAt: m.lastCollectedAt, Free: &available, Total: &total}
			for j := 0; j < total; j++ {
				code := 2
				if j < available {
					code = 0
				}
				s.Ports = append(s.Ports, Port{j + 1, code, labels[code]})
			}
			if i == 1 {
				s = Station{ID: id, State: "error", Message: "测试设备离线", issue: issueOffline}
			}
			m.cache[id] = withDiagnostics(s, m.cache[id])
		}
		round++
		m.statusRevision++
	}
	os.Setenv("CHARGER_STATS_DB", ":memory:")
	m.stats, err = openStats()
	if err != nil {
		return err
	}
	defer m.stats.Close()
	// Illustrative history for the demo only, with a missing hour at 03:00.
	now := time.Now().Unix() / 3600
	for h := now - 167; h < now; h++ {
		if (h+8)%24 == 3 {
			continue
		}
		for i := 1; i < len(m.groups); i++ {
			if _, err := m.stats.Exec("INSERT INTO hourly VALUES(?,?,?,?)", m.groups[i].Name, h, (h/7+int64(i))%5, 4); err != nil {
				return err
			}
		}
	}
	sample := func() {
		seed()
		if err := saveHistory(m.stats, m.snapshot(context.Background())); err != nil {
			log.Print(err)
		}
	}
	sample()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	go func() {
		for range ticker.C {
			sample()
		}
	}()
	traffic, stopTraffic, err := startTraffic(m.stats)
	if err != nil {
		return err
	}
	defer stopTraffic()
	admin := adminServer{db: m.stats, config: settings, scope: "本地演示实例", monitor: m}
	stopAdmin, err := admin.start("18768")
	if err != nil {
		return err
	}
	defer stopAdmin()
	addr := "127.0.0.1:18767"
	if os.Getenv("CHARGER_STAGING_CONTAINER") == "1" {
		addr = "0.0.0.0:18767"
	}
	log.Printf("本地验收环境 http://%s/", addr)
	return http.ListenAndServe(addr, handler(m, traffic))
}
