package admin

import (
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/store"
)

func TestAdminCookieReplacementStaysWriteOnly(t *testing.T) {
	cfg := config.Config{Groups: []config.DeviceGroup{{Name: "A", DeviceIDs: []string{"12345678"}}}}
	path := filepath.Join(t.TempDir(), "settings.json")
	a, err := LoadSettings(path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.Apply = func([]config.DeviceGroup, []string, string, [2]string) {}
	app := echo.New()
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := Server{DB: db, Settings: a, Scope: "test"}
	_, stop, err := store.StartTraffic(db)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	app.GET("/", server.dashboard)
	app.POST("/settings", a.save)
	const secret = "PHPSESSID=aaaaaaaaaaaaaaaaaaaaaaaa"
	for _, value := range []string{secret, ""} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("credential appeared in page")
		}
		match := regexp.MustCompile(`name="token" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
		if len(match) != 2 {
			t.Fatal("missing form token")
		}
		form := url.Values{"groups": {"A | 12345678"}, "token": {match[1]}, "cookie": {value}}
		r := httptest.NewRequest("POST", "/settings", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w = httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 303 {
			t.Fatal(w.Code)
		}
	}
	if _, err = LoadSettings(path, &cfg); err != nil || cfg.Cookie != secret {
		t.Fatal("credential not restored")
	}
}
