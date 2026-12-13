package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
)

type adminSettings struct {
	BackupCookies []string      `json:"backup_cookies,omitempty"`
	Groups        []DeviceGroup `json:"groups"`
	Cookie        string        `json:"cookie,omitempty"`
}
type adminConfig struct {
	primary string
	backups [2]string
	mu      sync.Mutex
	path    string
	saved   adminSettings
	groups  []DeviceGroup
	token   string
	demo    bool
	loaded  bool
	apply   func([]DeviceGroup, []string, string, [2]string)
}

func newAdminConfig(path string, cfg *Config) (*adminConfig, error) {
	a := &adminConfig{path: path, primary: cfg.Cookie, backups: cfg.BackupCookies, groups: cfg.Groups, token: rand.Text()}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &a.saved) != nil {
		return nil, errors.New("后台配置文件格式错误")
	}
	a.loaded = true
	groups, ids, err := normalizeGroups(a.saved.Groups)
	if err != nil {
		return nil, err
	}
	if a.saved.Cookie != "" {
		if _, err := sessionID(a.saved.Cookie); err != nil {
			return nil, err
		}
		cfg.Cookie = a.saved.Cookie
	}
	if a.saved.BackupCookies != nil {
		if len(a.saved.BackupCookies) != 2 {
			return nil, errors.New("运营配置中的附加会话数量无效")
		}
		copy(cfg.BackupCookies[:], a.saved.BackupCookies)
	}
	if err := validateCookies(cfg.Cookie, cfg.BackupCookies); err != nil {
		return nil, err
	}
	a.primary, a.backups = cfg.Cookie, cfg.BackupCookies
	cfg.Groups, cfg.Devices, a.groups = groups, ids, groups
	return a, nil
}
func saveSettings(path string, settings adminSettings) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".charger-settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(settings)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

type settingsView struct {
	Configured    [3]bool
	Token, Groups string
	Source        string
	Saved         bool
}

func (a *adminConfig) view(saved bool) settingsView {
	a.mu.Lock()
	defer a.mu.Unlock()
	var lines []string
	for _, g := range a.groups {
		lines = append(lines, g.Name+" | "+strings.Join(g.DeviceIDs, ","))
	}
	source := "启动配置（YAML 或环境变量）"
	if a.loaded {
		source = "设备分组来自后台，主会话来自启动配置"
		if a.saved.Cookie != "" {
			source = "设备分组和主会话来自后台，覆盖启动配置"
		}
	}
	if a.demo {
		source = "演示专用配置，不影响真实服务"
	}
	return settingsView{Source: source, Token: a.token, Groups: strings.Join(lines, "\n"), Saved: saved, Configured: [3]bool{a.primary != "", a.backups[0] != "", a.backups[1] != ""}}
}
func (a *adminConfig) save(c *echo.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := c.Request()
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		return c.String(403, "无法验证页面来源，请重新打开管理后台后再保存。")
	}
	r.Body = http.MaxBytesReader(c.Response(), r.Body, 65536)
	if err := r.ParseForm(); err != nil {
		return c.String(400, "表单无效")
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("token")), []byte(a.token)) != 1 {
		return c.String(403, "页面已失效，请刷新后再保存")
	}
	if a.demo {
		for _, field := range []string{"cookie", "backup1", "backup2", "remove_backup1", "remove_backup2"} {
			if r.PostForm.Get(field) != "" {
				return c.String(400, "演示模式不能保存或验证平台 Cookie。请打开真实采集的管理后台。")
			}
		}
	}
	var input []DeviceGroup
	for _, line := range strings.Split(r.PostForm.Get("groups"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		at := strings.LastIndex(line, "|")
		if at < 0 {
			return c.String(400, "请用 | 分隔组名和设备编号")
		}
		ids := strings.Split(line[at+1:], ",")
		for i := range ids {
			ids[i] = strings.TrimSpace(ids[i])
		}
		input = append(input, DeviceGroup{strings.TrimSpace(line[:at]), ids})
	}
	groups, ids, err := normalizeGroups(input)
	if err != nil {
		return c.String(400, err.Error())
	}
	next := adminSettings{Groups: groups, Cookie: a.saved.Cookie, BackupCookies: a.saved.BackupCookies}
	if value := strings.TrimSpace(r.PostForm.Get("cookie")); value != "" {
		id, err := sessionID(value)
		if err != nil {
			return c.String(400, err.Error())
		}
		next.Cookie = "PHPSESSID=" + id
	}
	primary := a.primary
	if next.Cookie != "" {
		primary = next.Cookie
	}
	backups := a.backups
	for i, name := range []string{"backup1", "backup2"} {
		value := strings.TrimSpace(r.PostForm.Get(name))
		remove := r.PostForm.Get("remove_"+name) == "on"
		if remove && value != "" {
			return c.String(400, "不能同时替换和移除同一会话")
		}
		if !remove && value == "" {
			continue
		}
		backups[i] = ""
		if value != "" {
			id, err := sessionID(value)
			if err != nil {
				return c.String(400, err.Error())
			}
			backups[i] = "PHPSESSID=" + id
		}
		next.BackupCookies = backups[:]
	}
	if err := validateCookies(primary, backups); err != nil {
		return c.String(400, err.Error())
	}
	if err := saveSettings(a.path, next); err != nil {
		return c.String(500, "保存失败，请检查运营配置目录的写权限")
	}
	a.primary, a.backups = primary, backups
	a.saved, a.groups, a.token, a.loaded = next, groups, rand.Text(), true
	a.apply(groups, ids, primary, backups)
	if a.demo {
		return c.Redirect(303, "/?saved=1#settings")
	}
	return c.Redirect(303, "/?saved=1#collection")
}

func adminPassword() (string, error) {
	file := os.Getenv("CHARGER_ADMIN_PASSWORD_FILE")
	if file == "" {
		return "", errors.New("请设置 CHARGER_ADMIN_PASSWORD_FILE 指向管理员密码文件")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("无法读取管理员密码文件")
	}
	pass := strings.TrimSpace(string(raw))
	if len(pass) < 16 {
		return "", errors.New("管理员密码至少需要16个字符")
	}
	return pass, nil
}
func adminGuard(addr, port, password string) echo.MiddlewareFunc {
	expected := sha256.Sum256([]byte(password))
	var mu sync.Mutex
	var failures int
	var reset time.Time
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			r := c.Request()
			if r.Host != addr && r.Host != "localhost:"+port {
				return c.NoContent(403)
			}
			h := c.Response().Header()
			h.Set("Cache-Control", "no-store")
			h.Set("Referrer-Policy", "same-origin")
			h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
			user, pass, ok := r.BasicAuth()
			if ok {
				mu.Lock()
				now := time.Now()
				if !now.Before(reset) {
					failures = 0
					reset = now.Add(time.Minute)
				}
				if failures >= 10 {
					mu.Unlock()
					h.Set("Retry-After", "60")
					return c.NoContent(429)
				}
				actual := sha256.Sum256([]byte(pass))
				valid := subtle.ConstantTimeCompare(expected[:], actual[:]) == 1 && user == "admin"
				if valid {
					failures = 0
				} else {
					failures++
				}
				mu.Unlock()
				if valid {
					return next(c)
				}
			}
			h.Set("WWW-Authenticate", `Basic realm="GZU Operations", charset="UTF-8"`)
			return c.String(401, "请使用管理员账号登录")
		}
	}
}
