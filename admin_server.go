package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"github.com/labstack/echo/v5"
	"html/template"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

//go:embed web/traffic.html
var trafficHTML string

//go:embed web/traffic.js
var trafficJS []byte

var trafficPage = template.Must(template.New("traffic").Parse(trafficHTML))

type adminServer struct {
	db        *sql.DB
	config    *adminConfig
	scope     string
	monitor   *Monitor
	localMode bool
}

func (a *adminServer) start(port string) (func(), error) {
	if port == "" {
		return func() {}, nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("CHARGER_ADMIN_PORT 需为有效端口")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(n))
	password, err := resolveAdminPassword(a.localMode)
	if err != nil {
		return nil, err
	}
	if a.config != nil && a.config.demo && a.db != nil {
		if err := initDeviceEvents(a.db); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	admin := &http.Server{Handler: a.routes(addr, strconv.Itoa(n), password), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	go func() {
		if err := admin.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("流量后台：%v", err)
		}
	}()
	log.Printf("流量后台 http://%s", addr)
	if a.localMode && os.Getenv("CHARGER_ADMIN_PASSWORD_FILE") == "" {
		log.Print("本机后台使用默认登录：admin / admin；请勿将该端口转发到其他机器")
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		admin.Shutdown(ctx)
	}, nil
}

func (a *adminServer) routes(addr, port, password string) *echo.Echo {
	app := echo.New()
	app.Use(adminGuard(addr, port, password))
	app.GET("/", a.dashboard)
	app.GET("/settings", func(c *echo.Context) error { return c.Redirect(302, "/#settings") })
	app.GET("/metrics", a.dashboard)
	app.GET("/collection", a.collection)
	app.GET("/events", a.events)
	app.GET("/traffic.js", func(c *echo.Context) error { return c.Blob(200, "application/javascript", trafficJS) })
	app.POST("/settings", a.config.save)
	return app
}

func (a *adminServer) events(c *echo.Context) error {
	result := struct {
		Events []deviceEvent `json:"events"`
	}{Events: []deviceEvent{}}
	if a.db == nil && a.config != nil && a.config.demo {
		return c.JSON(http.StatusOK, result)
	}
	if a.db != nil {
		events, err := readDeviceEvents(c.Request().Context(), a.db, time.Now())
		if err == nil {
			result.Events = events
			return c.JSON(http.StatusOK, result)
		}
	}
	return c.NoContent(http.StatusServiceUnavailable)
}

func (a *adminServer) collection(c *echo.Context) error {
	c.Response().Header().Set("Content-Type", "text/html; charset=utf-8")
	return trafficPage.ExecuteTemplate(c.Response(), "collection", a.monitor.collectionView(a.config.demo))
}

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

func (t *adminServer) dashboard(c *echo.Context) error {
	now := time.Now().In(beijing)
	year, month, day := now.Date()
	midnight := time.Date(year, month, day, 0, 0, 0, 0, beijing).Unix() / 3600
	hour := now.Unix() / 3600
	var data struct {
		FirstHour                                           string
		TotalRequests, TotalViews, TotalStatus, TotalErrors int64
		SessionChecks                                       []sessionCheck
		Settings                                            settingsView
		Collection                                          collectionView
		Scope                                               string
		Date                                                string
		DAU, Views, Requests, Peak, Status                  int64
		Routes                                              []routeTraffic
		Hours                                               []hourTraffic
	}
	data.Scope = t.scope
	data.Date = now.Format("2006-01-02 15:04:05")
	ctx := c.Request().Context()
	checks, err := readSessionChecks(ctx, t.db)
	if err != nil {
		return err
	}
	data.SessionChecks = checks
	var first sql.NullInt64
	if err := t.db.QueryRowContext(ctx, `SELECT MIN(first_hour), COALESCE(SUM(requests),0), COALESCE(SUM(views),0), COALESCE(SUM(status),0), COALESCE(SUM(errors),0)
 FROM (SELECT first_hour, requests, views, status, errors FROM traffic_archive
 UNION ALL SELECT MIN(hour), SUM(requests), SUM(views), SUM(CASE WHEN path='/api/status' THEN requests ELSE 0 END), SUM(errors) FROM traffic_hour)`).Scan(&first, &data.TotalRequests, &data.TotalViews, &data.TotalStatus, &data.TotalErrors); err != nil {
		return err
	}
	if first.Valid {
		data.FirstHour = time.Unix(first.Int64*3600, 0).In(beijing).Format("2006-01-02 15:00")
	}
	if err := t.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM daily_visits WHERE day=?", now.Format(time.DateOnly)).Scan(&data.DAU); err != nil {
		return err
	}
	rows, err := t.db.QueryContext(ctx, `SELECT hour,path,requests,errors,bytes,micros,views FROM traffic_hour WHERE hour BETWEEN ? AND ? ORDER BY path,hour`, hour-23, hour)
	if err != nil {
		return err
	}
	defer rows.Close()
	hours := make(map[int64]int64)
	routes := make(map[string]trafficCounts)
	var order []string
	for rows.Next() {
		var h int64
		var path string
		var n trafficCounts
		if err := rows.Scan(&h, &path, &n.Requests, &n.Errors, &n.Bytes, &n.Micros, &n.Views); err != nil {
			return err
		}
		hours[h] += n.Requests
		if h < midnight {
			continue
		}
		if _, ok := routes[path]; !ok {
			order = append(order, path)
		}
		a := routes[path]
		a.add(n)
		routes[path] = a
		data.Requests += n.Requests
		data.Views += n.Views
		if path == "/api/status" {
			data.Status += n.Requests
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, path := range order {
		a := routes[path]
		data.Routes = append(data.Routes, routeTraffic{path, a.Requests, a.Errors, fmt.Sprintf("%.1f", float64(a.Bytes)/1024), fmt.Sprintf("%.2f", float64(a.Micros)/float64(a.Requests)/1000)})
	}
	data.Peak = 0
	for h := hour - 23; h <= hour; h++ {
		v := hours[h]
		if v > data.Peak {
			data.Peak = v
		}
		data.Hours = append(data.Hours, hourTraffic{Label: time.Unix(h*3600, 0).In(beijing).Format("15:00"), Count: v})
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
	data.Settings = t.config.view(c.QueryParam("saved") == "1")
	data.Collection = t.monitor.collectionView(t.config.demo)
	return trafficPage.Execute(c.Response(), data)
}
