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

func TestShortcutInstallRouting(t *testing.T) {
	const apple = "https://www.icloud.com/shortcuts/0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name, url string
		enabled   bool
	}{
		{"enabled", " " + apple + " ", true},
		{"disabled", "", false},
		{"non-apple", strings.Replace(apple, "www.icloud.com", "www.icloud.com.example.net", 1), false},
		{"http", strings.Replace(apple, "https:", "http:", 1), false},
		{"query", apple + "?next=https://example.net", false},
		{"path", apple + "/extra", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARGER_ICLOUD_SHORTCUT_URL", tc.url)
			m, err := monitor.New("http://127.0.0.1", config.Config{Devices: []string{testutil.Device}})
			if err != nil {
				t.Fatal(err)
			}
			h := New(m, nil, nil, nil)
			get := func(path string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				return w
			}
			home := get("/")
			if home.Code != 200 || strings.Contains(home.Body.String(), `href="/ios/install"`) != tc.enabled {
				t.Fatal("wrong install visibility")
			}
			install := get("/ios/install?url=https://example.net")
			if tc.enabled {
				if install.Code != 302 || install.Header().Get("Location") != apple {
					t.Fatal("wrong redirect")
				}
			} else if install.Code != 503 || install.Header().Get("Location") != "" || !strings.Contains(install.Body.String(), `href="/"`) {
				t.Fatal("unavailable route should link back home, not redirect")
			}
			if get("/api/query").Code != 200 {
				t.Fatal("shortcuts must be able to query without custom headers")
			}
		})
	}
}
