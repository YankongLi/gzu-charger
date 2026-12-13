package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/testutil"
)

func TestNoCookieFromWebOrAPI(t *testing.T) {
	m, err := monitor.New(monitor.Upstream, config.Config{Devices: []string{testutil.Device}})
	if err != nil {
		t.Fatal(err)
	}
	h := New(m, nil, nil, nil)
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
