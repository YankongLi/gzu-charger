package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/store"
)

func (m server) serveStatus(c *echo.Context) error {
	if c.Request().Header.Get("X-Local-Query") != "1" {
		return c.String(403, "请从查询页面访问\n")
	}
	raw, source, err := m.source.StatusResponse(c.Request().Context())
	if err != nil {
		return err
	}
	c.Response().Header().Set("X-Status-Cache", source)
	return c.JSONBlob(200, raw)
}

func (m server) query(c *echo.Context) error {
	s := m.source.Snapshot(c.Request().Context())
	name := c.QueryParam("group")
	var lines []string
	for _, g := range s.Groups {
		if name != "" && g.Name != name {
			continue
		}
		state := "状态未知"
		if g.KnownDevices > 0 {
			state = fmt.Sprintf("已知空闲 %d / %d", g.Free, g.Total)
		}
		lines = append(lines, g.Name+" · "+state)
	}
	if len(lines) == 0 {
		return c.String(404, "404 page not found\n")
	}
	return c.String(200, strings.Join(lines, "\n")+"\n")
}

func live(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{"state": "live"})
}

func (m server) ready(c *echo.Context) error {
	view := m.source.Ready()
	status := http.StatusServiceUnavailable
	if view.State == "ready" {
		status = http.StatusOK
	}
	return c.JSON(status, view)
}

func (m server) health(c *echo.Context) error {
	s := m.source.Snapshot(c.Request().Context())
	code := 200
	if s.Summary.Known == 0 {
		code = 503
	}
	return c.JSON(code, map[string]any{"auth": s.AuthState, "known": s.Summary.Known, "unknown": s.Summary.Unknown, "last_collected_at": s.LastCollectedAt})
}

func (m server) history(c *echo.Context) error {
	name := c.QueryParam("group")
	if m.stats == nil {
		return c.String(503, "未启用历史\n")
	}

	points, err := store.History(c.Request().Context(), m.stats, name)
	if err != nil {
		return c.String(503, "读取历史失败\n")
	}
	return c.JSON(200, points)
}
