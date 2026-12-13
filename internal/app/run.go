// Package app assembles the service and manages its lifecycle.
package app

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"gzu-charge-monitor/internal/admin"
	"gzu-charge-monitor/internal/api"
	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/monitor"
	"gzu-charge-monitor/internal/store"
)

func Run(args []string) error {
	if len(args) == 1 && (args[0] == "--staging" || args[0] == "--demo") {
		return runStaging()
	}
	if len(args) == 1 && args[0] == "--stats" {
		return printStats()
	}

	localAdmin := len(args) > 0 && args[0] == "--local-admin"
	if localAdmin {
		if err := admin.ConfigureLocalAdmin(); err != nil {
			return errors.New("无法设置本机管理后台端口")
		}
		args = args[1:]
	}
	return runService(args, localAdmin)
}

func runService(args []string, localAdmin bool) error {
	cfg, err := config.Load(os.Getenv, args)
	if err != nil {
		return err
	}
	dbPath := os.Getenv("CHARGER_STATS_DB")
	if dbPath == "" {
		dbPath = "visits.sqlite"
	}
	overrides, err := admin.LoadSettings(filepath.Join(filepath.Dir(dbPath), "charger-settings.json"), &cfg)
	if err != nil {
		return err
	}
	m, err := monitor.New(monitor.Upstream, cfg)
	if err != nil {
		return err
	}
	closeCache, err := m.OpenStatusCache()
	if err != nil {
		return err
	}
	defer closeCache()

	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	m.AttachStore(db)
	traffic, stopTraffic, err := store.StartTraffic(db)
	if err != nil {
		return err
	}
	defer stopTraffic()
	if err := m.RestoreLatest(); err != nil {
		return err
	}

	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return errors.New("无法监听地址，请检查 CHARGER_ADDR 或端口占用")
	}
	defer listener.Close()
	srv := &http.Server{Handler: api.New(m, db, cfg.Places, traffic), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 135 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	worker := monitor.NewCollector(ctx, m, cfg)
	defer worker.Stop()
	overrides.Apply = worker.Apply
	dashboard := admin.Server{DB: db, Settings: overrides, Scope: "真实采集实例", Source: m, LocalMode: localAdmin}
	stopAdmin, err := dashboard.Start(os.Getenv("CHARGER_ADMIN_PORT"))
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
	if m.Ready().Auth == "unconfigured" {
		log.Print("尚未配置 Cookie：请在 config.yaml 中填写 cookie 后重启；当前不请求设备平台")
	}
	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		return errors.New("查询服务已停止")
	}
	stop()
	<-done
	return nil
}
