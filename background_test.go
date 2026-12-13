package main

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackgroundRunsWithoutBrowserAndStopsOnExpiry(t *testing.T) {
	var calls atomic.Int32
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, goodBody())
		} else {
			fmt.Fprint(w, `{"code":"INVALID_TOKEN"}`)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 1)
	go func() { done <- m.background(ctx, 5*time.Millisecond, 10*time.Millisecond) }()
	select {
	case reason := <-done:
		if reason != "expired" {
			t.Fatal("失效后应停止后台")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("后台未执行")
	}
	if calls.Load() != 2 {
		t.Fatal("无浏览器也应采集，失效后停止")
	}
}

func TestBackgroundUnconfiguredAndCancellation(t *testing.T) {
	m, err := newMonitor(upstream, "", []string{testDevice})
	if err != nil {
		t.Fatal(err)
	}
	if reason := m.background(context.Background(), time.Minute, 2*time.Minute); reason != "unconfigured" {
		t.Fatal("无配置不应轮询")
	}
	active, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, goodBody()) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if reason := active.background(ctx, time.Minute, 2*time.Minute); reason != "stopped" {
		t.Fatal("取消上下文后应停止")
	}
}

func TestRefreshIntervalConfiguration(t *testing.T) {
	for _, seconds := range []string{"0", "-1", "29", "3601", "bad"} {
		if _, err := loadConfig(func(k string) string {
			if k == "CHARGER_REFRESH_INTERVAL_SECONDS" {
				return seconds
			}
			return ""
		}); err == nil {
			t.Fatal("应拒绝无效间隔")
		}
	}
	path := writeConfig(t, "cookie: ''\nrefresh_interval_seconds: 120\n")
	cfg, err := loadStartupConfig(func(string) string { return "" }, []string{"--config", path})
	if err != nil || cfg.RefreshIntervalSeconds != 120 {
		t.Fatalf("YAML间隔未生效: %v", err)
	}
}
