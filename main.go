package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
)

//go:embed web/index.html
var assets embed.FS

const upstream = "http://user.chargebox.ancharge.com"
const queryPath = "/index/equipment_api/getInfo"

var devicePattern = regexp.MustCompile(`^[0-9]{6,20}$`)
var sessionPattern = regexp.MustCompile(`^[A-Za-z0-9,-]{16,128}$`)
var labels = map[int]string{0: "空闲", 1: "禁用", 2: "占用", 3: "自己使用中", 4: "故障"}

type Config struct {
	BackupCookies          [2]string
	Places                 map[string]Place
	Cookie                 string
	Devices                []string
	Addr                   string
	RefreshIntervalSeconds int
	RefreshMinSeconds      int
	RefreshMaxSeconds      int
	ReadyMinPercent        int
	RoundTimeoutSeconds    int
	Groups                 []DeviceGroup
}

func loadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{Cookie: strings.TrimSpace(getenv("CHARGER_COOKIE")), Addr: strings.TrimSpace(getenv("CHARGER_ADDR"))}
	readyMinPercent, err := loadReadyMinPercent(getenv)
	if err != nil {
		return cfg, err
	}
	cfg.ReadyMinPercent = readyMinPercent
	cfg.RoundTimeoutSeconds, err = loadRoundTimeoutSeconds(getenv)
	if err != nil {
		return cfg, err
	}
	cfg.RefreshIntervalSeconds = 60
	cfg.RefreshMinSeconds, cfg.RefreshMaxSeconds = 60, 120
	if value := strings.TrimSpace(getenv("CHARGER_REFRESH_INTERVAL_SECONDS")); value != "" {
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds < 30 || seconds > 3600 {
			return cfg, errors.New("后台查询间隔必须为30至3600秒")
		}
		cfg.RefreshIntervalSeconds = seconds
		cfg.RefreshMinSeconds, cfg.RefreshMaxSeconds = seconds, seconds
	}

	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8767"
	}

	ids := strings.TrimSpace(getenv("CHARGER_DEVICE_IDS"))
	if ids == "" {
		ids = "1489017519,1122416766"
	}
	seen := make(map[string]bool)
	for _, id := range strings.FieldsFunc(ids, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' }) {
		if !devicePattern.MatchString(id) {
			return cfg, errors.New("CHARGER_DEVICE_IDS 包含无效设备编号")
		}
		if !seen[id] {
			cfg.Devices = append(cfg.Devices, id)
			seen[id] = true
		}
	}
	if len(cfg.Devices) == 0 || len(cfg.Devices) > 100 {
		return cfg, errors.New("启动配置需要1至100台设备")
	}
	cfg.Groups = []DeviceGroup{{Name: "我的充电点", DeviceIDs: append([]string(nil), cfg.Devices...)}}
	return cfg, nil
}

func sessionID(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(raw), "cookie:") {
		raw = strings.TrimSpace(raw[len("cookie:"):])
	}
	for _, pair := range strings.Split(raw, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && name == "PHPSESSID" && sessionPattern.MatchString(value) {
			return value, nil
		}
	}
	return "", errors.New("cookie 配置需包含有效的 PHPSESSID；配置值不会写入日志")
}

func handler(m *Monitor, traffic *trafficMeter) *echo.Echo {
	e := echo.New()
	if traffic != nil {
		e.Use(traffic.measure)
	}
	page, _ := assets.ReadFile("web/index.html")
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
	api.GET("/places", func(c *echo.Context) error { return c.JSON(200, m.places) })
	api.GET("/query", m.query)
	api.GET("/history", m.history)
	if m.stats != nil {
		api.POST("/active", m.recordActive)
	}
	e.GET("/*", func(c *echo.Context) error { return c.String(404, "404 page not found\n") })
	return e
}

func run() error {
	if len(os.Args) == 2 && (os.Args[1] == "--staging" || os.Args[1] == "--demo") {
		return runStaging()
	}
	if len(os.Args) == 2 && os.Args[1] == "--stats" {
		return printStats()
	}
	args := os.Args[1:]
	localAdmin := len(args) > 0 && args[0] == "--local-admin"
	if localAdmin {
		if err := configureLocalAdmin(); err != nil {
			return errors.New("无法设置本机管理后台端口")
		}
		args = args[1:]
	}
	return runService(args, localAdmin)
}
func runService(args []string, localAdmin bool) error {
	cfg, err := loadStartupConfig(os.Getenv, args)
	if err != nil {
		return err
	}
	dbPath := os.Getenv("CHARGER_STATS_DB")
	if dbPath == "" {
		dbPath = "visits.sqlite"
	}
	overrides, err := newAdminConfig(filepath.Join(filepath.Dir(dbPath), "charger-settings.json"), &cfg)
	if err != nil {
		return err
	}
	monitor, err := newMonitor(upstream, cfg.Cookie, cfg.Devices, cfg.BackupCookies[:]...)
	if err != nil {
		return err
	}
	monitor.refreshMin = time.Duration(cfg.RefreshMinSeconds) * time.Second
	monitor.refreshMax = time.Duration(cfg.RefreshMaxSeconds) * time.Second
	monitor.readyMinPercent = cfg.ReadyMinPercent
	monitor.roundTimeout = time.Duration(cfg.RoundTimeoutSeconds) * time.Second
	closeCache, err := monitor.openStatusCache()
	if err != nil {
		return err
	}
	defer closeCache()

	monitor.groups = cfg.Groups
	monitor.places = cfg.Places
	monitor.stats, err = openStats()
	if err != nil {
		return err
	}
	defer monitor.stats.Close()
	traffic, stopTraffic, err := startTraffic(monitor.stats)
	if err != nil {
		return err
	}
	defer stopTraffic()
	if err := monitor.restoreLatest(); err != nil {
		return err
	}

	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return errors.New("无法监听地址，请检查 CHARGER_ADDR 或端口占用")
	}
	defer listener.Close()
	srv := &http.Server{Handler: handler(monitor, traffic), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 135 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	worker := newCollector(ctx, monitor, cfg)
	defer worker.stop()
	overrides.apply = worker.apply
	admin := adminServer{db: monitor.stats, config: overrides, scope: "真实采集实例", monitor: monitor, localMode: localAdmin}
	stopAdmin, err := admin.start(os.Getenv("CHARGER_ADMIN_PORT"))
	if err != nil {
		return err
	}
	defer stopAdmin()
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Printf("Go 查询器已启动：http://%s（Cookie 不写入日志或网页）", cfg.Addr)
	monitor.mu.Lock()
	unconfigured := monitor.auth == "unconfigured"
	monitor.mu.Unlock()
	if unconfigured {
		log.Print("尚未配置 Cookie：请在 config.yaml 中填写 cookie 后重启；当前不请求设备平台")
	}
	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		return errors.New("查询服务已停止")
	}
	stop()
	<-done
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
