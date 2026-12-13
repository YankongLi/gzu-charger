package api

import (
	"regexp"
	"time"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/store"
)

var visitorPattern = regexp.MustCompile("^[a-f0-9]{32}$")

func (m server) recordActive(c *echo.Context) error {
	r := c.Request()
	id := r.Header.Get("X-Visitor-ID")
	if !visitorPattern.MatchString(id) {
		return c.String(400, "无效访客标识\n")
	}
	for _, g := range m.source.Snapshot(r.Context()).Groups {
		if g.KnownDevices == 0 {
			continue
		}
		day := time.Now().In(store.Beijing).Format(time.DateOnly)
		err := store.RecordVisit(r.Context(), m.stats, day, id)
		if err != nil {
			return c.String(503, "统计暂不可用\n")
		}
		return c.String(200, day)
	}
	return c.NoContent(204)
}

func measure(t *store.TrafficMeter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			start := time.Now()
			err := next(c)
			response, status := echo.ResolveResponseStatus(c.Response(), err)
			path := c.Request().URL.Path
			switch path {
			case "/", "/healthz", "/api/status", "/api/active", "/api/history", "/api/places", "/api/query":
			default:
				path = "其他路径"
			}
			n := store.TrafficCounts{Requests: 1, Micros: time.Since(start).Microseconds()}
			if response != nil {
				n.Bytes = response.Size
			}
			if status >= 400 {
				n.Errors = 1
			}
			if path == "/" && status == 200 && c.Request().Method == "GET" {
				n.Views = 1
			}

			t.Record(start, path, n)
			return err
		}
	}
}
