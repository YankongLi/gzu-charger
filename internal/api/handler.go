// Package api serves public queries and health probes.
package api

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/web"
)

// Source exposes only read paths. HTTP requests cannot start collection.
type Source interface {
	Snapshot(context.Context) status.Snapshot
	StatusResponse(context.Context) ([]byte, string, error)
	Ready() status.Readiness
}

type server struct {
	source Source
	stats  *sql.DB
}

func New(source Source, db *sql.DB, places map[string]config.Place, traffic *store.TrafficMeter) *echo.Echo {
	m := server{source: source, stats: db}
	e := echo.New()
	if traffic != nil {
		e.Use(measure(traffic))
	}
	page := web.Index
	shortcut := newShortcutInstall(os.Getenv("CHARGER_ICLOUD_SHORTCUT_URL"))
	page = shortcut.home(page)
	var limits minuteLimits
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			r := c.Request()
			h := c.Response().Header()
			if strings.HasPrefix(r.URL.Path, "/api/") && !limits.allow(r.RemoteAddr, time.Now()) {
				h.Set("Retry-After", "60")
				return c.String(429, "请求过于频繁\n")
			}
			h.Set("Cache-Control", "no-store")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-src https://www.openstreetmap.org; frame-ancestors 'none'; base-uri 'none'")
			// Preserve the existing read-only contract, including unknown paths.
			if r.URL.Path == "/api/active" && m.stats != nil {
				if r.Method != http.MethodPost {
					h.Set("Allow", "POST")
					return c.String(405, "需要 POST\n")
				}
			} else if r.Method != http.MethodGet {
				h.Set("Allow", "GET")
				return c.String(405, "只支持只读查询\n")
			}
			return next(c)
		}
	})
	e.GET("/", func(c *echo.Context) error { return c.HTMLBlob(200, page) })
	e.GET("/ios/install", shortcut.serve)
	e.GET("/livez", live)
	e.GET("/readyz", m.ready)
	e.GET("/healthz", m.health)
	api := e.Group("/api")
	api.GET("/status", m.serveStatus)
	api.GET("/places", func(c *echo.Context) error { return c.JSON(200, places) })
	api.GET("/query", m.query)
	api.GET("/history", m.history)
	if m.stats != nil {
		api.POST("/active", m.recordActive)
	}
	e.GET("/*", func(c *echo.Context) error { return c.String(404, "404 page not found\n") })
	return e
}
