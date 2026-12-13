package admin

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func TestAdminSaveShowsNewCollectionResult(t *testing.T) {
	started, finish := make(chan struct{}, 1), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("PHPSESSID")
		if err != nil {
			t.Error("no session on platform request")
			w.WriteHeader(401)
			return
		}
		if cookie.Value == testutil.OldSession {
			w.Write([]byte(`{"code":"INVALID_TOKEN","data":null}`))
			return
		}
		if cookie.Value != testutil.NewSession {
			t.Error("unexpected session")
			w.WriteHeader(401)
			return
		}
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-finish:
			w.Write([]byte(testutil.GoodBody()))
		case <-r.Context().Done():
		}
	}))
	defer up.Close()
	cfg := config.Config{Cookie: "PHPSESSID=" + testutil.OldSession, Devices: []string{testutil.Device}, Groups: []config.DeviceGroup{{Name: "我的充电点", DeviceIDs: []string{testutil.Device}}}}
	m, err := monitor.New(up.URL, cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "charger-settings.json")
	settings, err := LoadSettings(path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	worker := monitor.NewCollector(t.Context(), m, cfg)
	defer worker.Stop()
	settings.Apply = worker.Apply
	server := Server{Source: m, Settings: settings}
	app := echo.New()
	const host = "127.0.0.1:8768"
	const pass = "local-test-password"
	app.Use(adminGuard(host, "8768", pass))
	app.GET("/collection", server.collection)
	app.POST("/settings", settings.save)
	serve := func(method, endpoint, body string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+host+endpoint, strings.NewReader(body))
		if auth {
			r.SetBasicAuth("admin", pass)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), testutil.OldSession) || strings.Contains(w.Body.String(), testutil.NewSession) {
			t.Fatal("session leaked in admin response")
		}
		return w
	}
	await := func(state string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for m.CollectionView(false).State != state {
			if time.Now().After(deadline) {
				t.Fatalf("wait for %s, got %s", state, m.CollectionView(false).State)
			}
			time.Sleep(time.Millisecond)
		}
	}
	await("expired")
	if w := serve("GET", "/collection", "", false); w.Code != 401 {
		t.Fatal("unauthenticated status request", w.Code)
	}
	if w := serve("GET", "/collection", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), "INVALID_TOKEN") {
		t.Fatal("missing expired reason")
	}
	form := url.Values{"groups": {cfg.Groups[0].Name + " | " + testutil.Device}, "token": {settings.view(false).Token}, "cookie": {"PHPSESSID=" + testutil.NewSession}}
	if w := serve("POST", "/settings", form.Encode(), true); w.Code != 303 || w.Header().Get("Location") != "/?saved=1#collection" {
		t.Fatal("save did not redirect to latest collection", w.Code)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("reload did not collect with the new session")
	}
	v := m.CollectionView(false)
	if v.State != "running" || v.Known != 0 || v.Last != "" || v.Slots[0].State != "waiting" {
		t.Fatal("previous result survived new-session verification")
	}
	close(finish)
	await("healthy")
	if w := serve("GET", "/collection", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), "会话验证通过") {
		t.Fatal("missing successful verification")
	}
	if updated, err := LoadSettings(path, &cfg); err != nil || !updated.loaded || cfg.Cookie != "PHPSESSID="+testutil.NewSession {
		t.Fatal("new settings did not persist")
	}
}

func TestDemoDoesNotSaveOrValidatePlatformSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charger-settings.json")
	cfg := config.Config{Groups: []config.DeviceGroup{{Name: "演示组", DeviceIDs: []string{testutil.Device}}}}
	cfg.Devices = []string{testutil.Device}
	a, err := LoadSettings(path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.Demo = true
	calls := 0
	a.Apply = func([]config.DeviceGroup, []string, string, [2]string) { calls++ }
	m, err := monitor.New("http://127.0.0.1", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, stop, err := store.StartTraffic(db)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	server := Server{DB: db, Settings: a, Source: m}
	app := echo.New()
	app.GET("/", server.dashboard)
	app.POST("/settings", a.save)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "演示模式") || strings.Contains(w.Body.String(), `name="cookie"`) {
		t.Fatal("demo still offers credential input")
	}
	form := url.Values{"groups": {"测试组 | " + testutil.Device}, "token": {a.view(false).Token}, "cookie": {"PHPSESSID=" + testutil.NewSession}}
	post := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/settings", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	if w := post(); w.Code != 400 || calls != 0 || strings.Contains(w.Body.String(), testutil.NewSession) {
		t.Fatal("demo must reject session submission")
	}
	form.Del("cookie")
	if w := post(); w.Code != 303 || calls != 1 {
		t.Fatal("demo should still allow group configuration")
	}
}
