package monitor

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

	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/testutil"
)

func mockMonitor(t *testing.T, h http.HandlerFunc) (*Monitor, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m, err := newMonitor(srv.URL, "PHPSESSID="+testutil.OldSession, []string{testutil.Device})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.client.CloseIdleConnections)
	return m, srv
}

func TestSummaryAllowlist(t *testing.T) {
	s, err := summarize([]byte(testutil.GoodBody()), testutil.Device)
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
		strings.Replace(testutil.GoodBody(), "[2,0,4]", "[2,0,99]", 1),
		strings.Replace(testutil.GoodBody(), "[2,0,4]", "[2,null,4]", 1),
		strings.Replace(testutil.GoodBody(), "[2,0,4]", "[2,0]", 1),
		strings.Replace(testutil.GoodBody(), testutil.Device, "0000000000", 1),
	} {
		if _, err := summarize([]byte(body), testutil.Device); err == nil {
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
			if c.Value != testutil.OldSession {
				t.Error("初始会话错误")
			}
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: testutil.NewSession, Path: "/"})
		} else if c.Value != testutil.NewSession {
			t.Error("未使用更新后的会话")
		}
		fmt.Fprint(w, testutil.GoodBody())
	})
	a := m.collect(context.Background())
	b := m.Snapshot(context.Background())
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
				w.Header().Add("Set-Cookie", "PHPSESSID="+testutil.NewSession+"; Path=/; "+suffix)
				fmt.Fprint(w, testutil.GoodBody())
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

func TestAPIHasNoCredential(t *testing.T) {
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, testutil.GoodBody()) })
	data, _ := json.Marshal(m.collect(context.Background()))
	for _, v := range []string{testutil.OldSession, testutil.NewSession, "PHPSESSID", "PRIVATE_ORDER"} {
		if strings.Contains(string(data), v) {
			t.Fatal("敏感字段不应出现在API输出")
		}
	}
}
func TestAuthenticatedHTTPFlow(t *testing.T) {
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, testutil.GoodBody()) })
	m.collect(context.Background())
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = api.New(m, m.stats, nil, nil)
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
