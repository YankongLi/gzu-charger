package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
)

type Place struct {
	Campus   string   `yaml:"campus" json:"campus"`
	Provider string   `yaml:"provider" json:"provider"`
	Lat      *float64 `yaml:"latitude" json:"latitude,omitempty"`
	Lon      *float64 `yaml:"longitude" json:"longitude,omitempty"`
}

// Store the last complete observation in each hour, excluding partially known groups.
func saveHistory(db *sql.DB, s Snapshot) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hour := s.LastCollectedAt / 3600000
	for _, g := range s.Groups {
		if g.KnownDevices == 0 || g.UnknownDevices != 0 {
			continue
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO hourly VALUES(?,?,?,?)", g.Name, hour, g.Free, g.Total); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM hourly WHERE hour<=?", hour-168); err != nil {
		return err
	}
	return tx.Commit()
}

func (m *Monitor) query(c *echo.Context) error {
	s := m.snapshot(c.Request().Context())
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

func (m *Monitor) ready(c *echo.Context) error {
	m.mu.Lock()
	view := m.readinessLocked(time.Now())
	m.mu.Unlock()
	status := http.StatusServiceUnavailable
	if view.State == "ready" {
		status = http.StatusOK
	}
	return c.JSON(status, view)
}

func (m *Monitor) health(c *echo.Context) error {
	s := m.snapshot(c.Request().Context())
	code := 200
	if s.Summary.Known == 0 {
		code = 503
	}
	return c.JSON(code, map[string]any{"auth": s.AuthState, "known": s.Summary.Known, "unknown": s.Summary.Unknown, "last_collected_at": s.LastCollectedAt})
}

func (m *Monitor) history(c *echo.Context) error {
	name := c.QueryParam("group")
	if m.stats == nil {
		return c.String(503, "未启用历史\n")
	}
	rows, err := m.stats.QueryContext(c.Request().Context(), "SELECT hour,free,total FROM hourly WHERE name=? AND hour>? ORDER BY hour", name, time.Now().Unix()/3600-168)
	if err != nil {
		return c.String(503, "读取历史失败\n")
	}
	defer rows.Close()
	points := make([][3]int64, 0)
	for rows.Next() {
		var p [3]int64
		if err = rows.Scan(&p[0], &p[1], &p[2]); err != nil {
			return c.String(503, "读取历史失败\n")
		}
		points = append(points, p)
	}
	if rows.Err() != nil {
		return c.String(503, "读取历史失败\n")
	}
	return c.JSON(200, points)
}
