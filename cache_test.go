package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPageRefreshNeverRequestsUpstream(t *testing.T) {
	var calls atomic.Int32
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); fmt.Fprint(w, goodBody()) })
	h := handler(m, nil)
	read := func() {
		r := httptest.NewRequest("GET", "http://127.0.0.1:8767/api/status", nil)
		r.Header.Set("X-Local-Query", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal("缓存接口失败")
		}
	}
	for i := 0; i < 10; i++ {
		read()
	}
	if calls.Load() != 0 {
		t.Fatal("空缓存读取不能采集")
	}
	m.collect(context.Background())
	if calls.Load() != 1 {
		t.Fatal("后台采集失败")
	}
	m.mu.Lock()
	s := m.cache[testDevice]
	s.QueriedAt = time.Now().Add(-10 * time.Minute).UnixMilli()
	m.cache[testDevice] = s
	m.mu.Unlock()
	for i := 0; i < 10; i++ {
		read()
	}
	if calls.Load() != 1 {
		t.Fatal("过期缓存读取不能采集")
	}
	if !m.snapshot(context.Background()).Stations[0].Stale {
		t.Fatal("缓存过期需标注")
	}
}
func TestCacheReadsNotBlockedByCollection(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { close(started); <-release; fmt.Fprint(w, goodBody()) })
	done := make(chan struct{})
	go func() { m.collect(context.Background()); close(done) }()
	<-started
	read := make(chan Snapshot, 1)
	go func() { read <- m.snapshot(context.Background()) }()
	select {
	case snapshot := <-read:
		if !snapshot.Collecting || snapshot.Stations[0].State != "pending" {
			t.Error("采集中应可读空缓存")
		}
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("缓存读取被网络请求阻塞")
	}
	close(release)
	<-done
}
func TestGroupsDeduplicateCollectionAndPartialCounts(t *testing.T) {
	path := writeConfig(t, "cookie: ''\nrefresh_min_seconds: 60\nrefresh_max_seconds: 120\ngroups:\n  - name: A\n    device_ids: ['1489017519', '1122416766']\n  - name: B\n    device_ids: ['1489017519']\n")
	cfg, err := loadStartupConfig(func(string) string { return "" }, []string{"--config", path})
	if err != nil || len(cfg.Devices) != 2 || len(cfg.Groups) != 2 {
		t.Fatalf("分组解析错误: %v", err)
	}
	var calls atomic.Int32
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("equipment_num") == testDevice {
			fmt.Fprint(w, goodBody())
		} else {
			fmt.Fprint(w, `{"code":"EQUIPMENT_OFFLINE"}`)
		}
	})
	m.devices = cfg.Devices
	m.groups = cfg.Groups
	s := m.collect(context.Background())
	if calls.Load() != 2 {
		t.Fatal("跨组设备应只采集一次")
	}
	if len(s.Groups) != 2 || s.Groups[0].KnownDevices != 1 || s.Groups[0].UnknownDevices != 1 || s.Groups[0].Free != 1 {
		t.Fatal("组汇总必须标注未知设备")
	}
	if s.Groups[1].Free != 1 {
		t.Fatal("共享缓存设备应可在多组展示")
	}
}
func TestRandomIntervalRange(t *testing.T) {
	for i := 0; i < 100; i++ {
		d := randomInterval(time.Minute, 2*time.Minute)
		if d < time.Minute || d > 2*time.Minute {
			t.Fatal("随机间隔超界")
		}
	}
	if randomInterval(time.Minute, time.Minute) != time.Minute {
		t.Fatal("固定边界错误")
	}
}
func TestInvalidGroupAndRangeConfig(t *testing.T) {
	for _, text := range []string{
		"groups: []\n",
		"groups:\n - name: A\n   device_ids: []\n",
		"groups:\n - name: A\n   device_ids: ['1489017519']\n - name: A\n   device_ids: ['1122416766']\n",
		"refresh_min_seconds: 120\nrefresh_max_seconds: 60\n",
		"refresh_min_seconds: 0\n",
	} {
		p := writeConfig(t, text)
		if _, err := loadStartupConfig(func(string) string { return "" }, []string{"--config", p}); err == nil {
			t.Fatal("应拒绝无效分组或范围")
		}
	}
}
