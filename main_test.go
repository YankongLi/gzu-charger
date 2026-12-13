package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const testDevice = "1489017519"
const oldSession = "aaaaaaaaaaaaaaaaaaaaaaaa"
const newSession = "bbbbbbbbbbbbbbbbbbbbbbbb"

func goodBody() string {
	return `{"code":1,"data":{"equipment_num":"1489017519","equipment_name":"测试设备","port_count":3,"port_status":[2,0,4],"port_status_info":[{"order_num":"PRIVATE_ORDER"}],"service_phone":"PRIVATE_PHONE"}}`
}
func mockMonitor(t *testing.T, h http.HandlerFunc) (*Monitor, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m, err := newMonitor(srv.URL, "PHPSESSID="+oldSession, []string{testDevice})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.client.CloseIdleConnections)
	return m, srv
}

func TestConfigEnvironmentAndSession(t *testing.T) {
	env := map[string]string{"CHARGER_COOKIE": "PHPSESSID=" + oldSession, "CHARGER_DEVICE_IDS": testDevice + "," + testDevice + ",1122416766"}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil || len(cfg.Devices) != 2 || cfg.Addr != "127.0.0.1:8767" {
		t.Fatalf("配置读取失败: %v", err)
	}
	id, err := sessionID("Cookie: extra=x; PHPSESSID=" + oldSession + "; other=y")
	if err != nil || id != oldSession {
		t.Fatal("会话提取失败")
	}
	_, err = sessionID("not-a-cookie")
	if err == nil {
		t.Fatal("应拒绝无效会话")
	}
	env["CHARGER_ADDR"] = "0.0.0.0:8767"
	if cfg, err = loadConfig(func(k string) string { return env[k] }); err != nil || cfg.Addr != env["CHARGER_ADDR"] {
		t.Fatal("显式设置的部署监听地址应生效")
	}
}

func TestSummaryAllowlist(t *testing.T) {
	s, err := summarize([]byte(goodBody()), testDevice)
	if err != nil || s.Free == nil || *s.Free != 1 || s.Ports[1].Number != 2 {
		t.Fatalf("统计错误: %v", err)
	}
	out, _ := json.Marshal(s)
	for _, private := range []string{"PRIVATE_ORDER", "PRIVATE_PHONE", "order_num", "PHPSESSID"} {
		if strings.Contains(string(out), private) {
			t.Fatalf("返回了不需要的字段 %s", private)
		}
	}
}
func TestMalformedStatesNotZero(t *testing.T) {
	for _, body := range []string{
		strings.Replace(goodBody(), "[2,0,4]", "[2,0,99]", 1),
		strings.Replace(goodBody(), "[2,0,4]", "[2,null,4]", 1),
		strings.Replace(goodBody(), "[2,0,4]", "[2,0]", 1),
		strings.Replace(goodBody(), testDevice, "0000000000", 1),
	} {
		if _, err := summarize([]byte(body), testDevice); err == nil {
			t.Fatal("不完整或未知数据应拒绝")
		}
	}
}
func TestCookieRotationAndReadOnlyCache(t *testing.T) {
	var calls atomic.Int32
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		c, err := r.Cookie("PHPSESSID")
		if err != nil {
			t.Error("缺少会话")
			return
		}
		if n == 1 {
			if c.Value != oldSession {
				t.Error("初始会话错误")
			}
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: newSession, Path: "/"})
		} else if c.Value != newSession {
			t.Error("未使用更新后的会话")
		}
		fmt.Fprint(w, goodBody())
	})
	a := m.collect(context.Background())
	b := m.snapshot(context.Background())
	if a.AuthState != "valid" || !b.Stations[0].Cached || calls.Load() != 1 {
		t.Fatal("缓存读取不得请求上游")
	}
	m.collect(context.Background())
	if calls.Load() != 2 {
		t.Fatal("每轮后台采集必须请求上游")
	}
}

func TestExpiredStopsRequestsAndDropsCounts(t *testing.T) {
	var calls atomic.Int32
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"code":"INVALID_TOKEN","data":null}`)
	})
	a := m.collect(context.Background())
	b := m.collect(context.Background())
	if a.AuthState != "expired" || b.AuthState != "expired" || a.Stations[0].Free != nil || calls.Load() != 1 {
		t.Fatal("失效后应停止网络请求且不显示0空闲")
	}
	if len(m.client.Jar.Cookies(m.base)) != 0 {
		t.Fatal("过期会话未清除")
	}
}
func TestDeletedAndSecureCookiesNotReused(t *testing.T) {
	for _, suffix := range []string{"Max-Age=0", "Secure"} {
		t.Run(suffix, func(t *testing.T) {
			m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Add("Set-Cookie", "PHPSESSID="+newSession+"; Path=/; "+suffix)
				fmt.Fprint(w, goodBody())
			})
			snapshot := m.collect(context.Background())
			if snapshot.AuthState != "expired" {
				t.Fatal("不应在HTTP上复用已删除或Secure会话")
			}
		})
	}
}
func TestRedirectIsNotFollowed(t *testing.T) {
	var visits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { visits.Add(1) }))
	defer other.Close()
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	snapshot := m.collect(context.Background())
	if visits.Load() != 0 || snapshot.Stations[0].State != "error" {
		t.Fatal("不得把会话跟随跳转发往其他地址")
	}
}
func TestNoCookieFromWebOrAPI(t *testing.T) {
	m, err := newMonitor(upstream, "", []string{testDevice})
	if err != nil {
		t.Fatal(err)
	}
	h := handler(m, nil)
	page := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://127.0.0.1:8767/", nil)
	h.ServeHTTP(page, req)
	if page.Code != 200 || strings.Contains(page.Body.String(), "type=\"password\"") || strings.Contains(page.Body.String(), "/api/session") {
		t.Fatal("界面不应有Cookie录入接口")
	}
	api := httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://127.0.0.1:8767/api/status", nil)
	req.Header.Set("X-Local-Query", "1")
	h.ServeHTTP(api, req)
	if !strings.Contains(api.Body.String(), `"auth_state":"unconfigured"`) {
		t.Fatal("没有配置凭据时不应尝试真实查询")
	}
	post := httptest.NewRecorder()
	req = httptest.NewRequest("POST", "http://127.0.0.1:8767/api/session", strings.NewReader(`{"cookie":"secret"}`))
	h.ServeHTTP(post, req)
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatal("不应允许网页设置Cookie")
	}
	denied := httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://127.0.0.1:8767/api/status", nil)
	h.ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatal("必须检查请求来源头")
	}
}
func TestAPIHasNoCredential(t *testing.T) {
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, goodBody()) })
	data, _ := json.Marshal(m.collect(context.Background()))
	for _, v := range []string{oldSession, newSession, "PHPSESSID", "PRIVATE_ORDER"} {
		if strings.Contains(string(data), v) {
			t.Fatal("敏感字段不应出现在API输出")
		}
	}
}
func TestAuthenticatedHTTPFlow(t *testing.T) {
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, goodBody()) })
	m.collect(context.Background())
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = handler(m, nil)
	srv.Start()
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/api/status", nil)
	req.Header.Set("X-Local-Query", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"free":1`) {
		t.Fatal("端到端查询未返回有效统计")
	}
}
