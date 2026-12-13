package admin

import (
	"fmt"
	"time"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/store"
)

type routeTraffic struct {
	Path             string
	Requests, Errors int64
	KiB, Millis      string
}
type hourTraffic struct {
	Label  string
	Count  int64
	Height int
}

func (t *Server) dashboard(c *echo.Context) error {
	now := time.Now().In(store.Beijing)
	hour := now.Unix() / 3600
	var data struct {
		store.TrafficReport
		SessionChecks []store.SessionCheck
		Settings      settingsView
		Collection    monitor.CollectionView
		Scope         string
		Date          string
		Peak          int64
		Routes        []routeTraffic
		Hours         []hourTraffic
	}
	data.Scope = t.Scope
	data.Date = now.Format("2006-01-02 15:04:05")
	ctx := c.Request().Context()
	checks, err := store.ReadSessionChecks(ctx, t.DB)
	if err != nil {
		return err
	}
	data.SessionChecks = checks
	report, err := store.ReadTraffic(ctx, t.DB, now)
	if err != nil {
		return err
	}
	data.TrafficReport = report
	for _, path := range report.Order {
		a := report.Routes[path]
		data.Routes = append(data.Routes, routeTraffic{path, a.Requests, a.Errors, fmt.Sprintf("%.1f", float64(a.Bytes)/1024), fmt.Sprintf("%.2f", float64(a.Micros)/float64(a.Requests)/1000)})
	}
	data.Peak = 0
	for h := hour - 23; h <= hour; h++ {
		v := report.Hours[h]
		if v > data.Peak {
			data.Peak = v
		}
		data.Hours = append(data.Hours, hourTraffic{Label: time.Unix(h*3600, 0).In(store.Beijing).Format("15:00"), Count: v})
	}
	if data.Peak > 0 {
		for i := range data.Hours {
			data.Hours[i].Height = int(100 * data.Hours[i].Count / data.Peak)
		}
	}
	c.Response().Header().Set("Content-Type", "text/html; charset=utf-8")
	if c.Path() == "/metrics" {
		return trafficPage.ExecuteTemplate(c.Response(), "metrics", data)
	}
	data.Settings = t.Settings.view(c.QueryParam("saved") == "1")
	data.Collection = t.Source.CollectionView(t.Settings.Demo)
	return trafficPage.Execute(c.Response(), data)
}
