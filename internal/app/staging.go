package app

import (
	"context"
	"crypto/rand"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gzu-charge-monitor/internal/admin"
	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/store"
)

// The preview runs the production handlers against an isolated, in-memory fixture.
func runStaging() error {
	readyMinPercent, err := config.LoadReadyMinPercent(os.Getenv)
	if err != nil {
		return err
	}
	ids := []string{"10000001", "10000002", "10000003", "10000004"}
	cfg := config.Config{Devices: ids, ReadyMinPercent: readyMinPercent, Groups: []config.DeviceGroup{
		{Name: "烟草学院 · 测试数据", DeviceIDs: ids[:2]},
		{Name: "27栋楼下 · 测试数据", DeviceIDs: ids[2:3]},
		{Name: "空位提醒体验 · 测试数据", DeviceIDs: ids[3:]},
	}}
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

	settings, err := admin.LoadSettings(filepath.Join(dir, "charger-settings.json"), &cfg)
	if err != nil {
		return err
	}
	settings.Demo = true
	// Staging never uses live credentials, including values in an old settings file.
	cfg.Cookie, cfg.BackupCookies = "", [2]string{}
	m, err := monitor.New(monitor.Upstream, cfg)
	if err != nil {
		return err
	}
	settings.Apply = m.ApplyDemoGroups
	closeCache, err := m.OpenStatusCache()
	if err != nil {
		return err
	}
	defer closeCache()
	round := 0
	os.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	// Illustrative history for the demo only, with a missing hour at 03:00.
	now := time.Now().Unix() / 3600
	for h := now - 167; h < now; h++ {
		if (h+8)%24 == 3 {
			continue
		}
		for i := 1; i < len(cfg.Groups); i++ {
			if _, err := db.Exec("INSERT INTO hourly VALUES(?,?,?,?)", cfg.Groups[i].Name, h, (h/7+int64(i))%5, 4); err != nil {
				return err
			}
		}
	}
	sample := func() {
		m.SeedDemo(round)
		round++
		if err := store.SaveHistory(db, m.Snapshot(context.Background())); err != nil {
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
	traffic, stopTraffic, err := store.StartTraffic(db)
	if err != nil {
		return err
	}
	defer stopTraffic()
	dashboard := admin.Server{DB: db, Settings: settings, Scope: "本地演示实例", Source: m}
	stopAdmin, err := dashboard.Start("18768")
	if err != nil {
		return err
	}
	defer stopAdmin()
	addr := "127.0.0.1:18767"
	if os.Getenv("CHARGER_STAGING_CONTAINER") == "1" {
		addr = "0.0.0.0:18767"
	}
	log.Printf("本地验收环境 http://%s/", addr)
	return http.ListenAndServe(addr, api.New(m, db, cfg.Places, traffic))
}
