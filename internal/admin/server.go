package admin

import (
	"context"
	"database/sql"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/web"
)

var trafficPage = template.Must(template.New("traffic").Parse(web.TrafficHTML))

type Server struct {
	DB        *sql.DB
	Settings  *Settings
	Scope     string
	Source    *monitor.Monitor
	LocalMode bool
}

func (a *Server) Start(port string) (func(), error) {
	if port == "" {
		return func() {}, nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("CHARGER_ADMIN_PORT 需为有效端口")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(n))
	password, err := resolveAdminPassword(a.LocalMode)
	if err != nil {
		return nil, err
	}
	if a.Settings != nil && a.Settings.Demo && a.DB != nil {
		if err := store.InitDeviceEvents(a.DB); err != nil {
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
	if a.LocalMode && os.Getenv("CHARGER_ADMIN_PASSWORD_FILE") == "" {
		log.Print("本机后台使用默认登录：admin / admin；请勿将该端口转发到其他机器")
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		admin.Shutdown(ctx)
	}, nil
}

func (a *Server) routes(addr, port, password string) *echo.Echo {
	app := echo.New()
	app.Use(adminGuard(addr, port, password))
	app.GET("/", a.dashboard)
	app.GET("/settings", func(c *echo.Context) error { return c.Redirect(302, "/#settings") })
	app.GET("/metrics", a.dashboard)
	app.GET("/collection", a.collection)
	app.GET("/events", a.events)
	app.GET("/traffic.js", func(c *echo.Context) error { return c.Blob(200, "application/javascript", web.TrafficJS) })
	app.POST("/settings", a.Settings.save)
	return app
}

func (a *Server) events(c *echo.Context) error {
	result := struct {
		Events []store.DeviceEvent `json:"events"`
	}{Events: []store.DeviceEvent{}}
	if a.DB == nil && a.Settings != nil && a.Settings.Demo {
		return c.JSON(http.StatusOK, result)
	}
	if a.DB != nil {
		events, err := store.ReadDeviceEvents(c.Request().Context(), a.DB, time.Now())
		if err == nil {
			result.Events = events
			return c.JSON(http.StatusOK, result)
		}
	}
	return c.NoContent(http.StatusServiceUnavailable)
}

func (a *Server) collection(c *echo.Context) error {
	c.Response().Header().Set("Content-Type", "text/html; charset=utf-8")
	return trafficPage.ExecuteTemplate(c.Response(), "collection", a.Source.CollectionView(a.Settings.Demo))
}
