// Package admin serves the loopback dashboard and handles validated settings changes.
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/labstack/echo/v5"

	"gzu-charge-monitor/internal/config"
)

type adminSettings struct {
	BackupCookies []string             `json:"backup_cookies,omitempty"`
	Groups        []config.DeviceGroup `json:"groups"`
	Cookie        string               `json:"cookie,omitempty"`
}
type Settings struct {
	primary string
	backups [2]string
	mu      sync.Mutex
	path    string
	saved   adminSettings
	groups  []config.DeviceGroup
	token   string
	Demo    bool
	loaded  bool
	Apply   func([]config.DeviceGroup, []string, string, [2]string)
}

func LoadSettings(path string, cfg *config.Config) (*Settings, error) {
	a := &Settings{path: path, primary: cfg.Cookie, backups: cfg.BackupCookies, groups: cfg.Groups, token: rand.Text()}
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
	groups, ids, err := config.NormalizeGroups(a.saved.Groups)
	if err != nil {
		return nil, err
	}
	if a.saved.Cookie != "" {
		if _, err := config.SessionID(a.saved.Cookie); err != nil {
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
	if err := config.ValidateCookies(cfg.Cookie, cfg.BackupCookies); err != nil {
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

func (a *Settings) view(saved bool) settingsView {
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
	if a.Demo {
		source = "演示专用配置，不影响真实服务"
	}
	return settingsView{Source: source, Token: a.token, Groups: strings.Join(lines, "\n"), Saved: saved, Configured: [3]bool{a.primary != "", a.backups[0] != "", a.backups[1] != ""}}
}
func (a *Settings) save(c *echo.Context) error {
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
	if a.Demo {
		for _, field := range []string{"cookie", "backup1", "backup2", "remove_backup1", "remove_backup2"} {
			if r.PostForm.Get(field) != "" {
				return c.String(400, "演示模式不能保存或验证平台 Cookie。请打开真实采集的管理后台。")
			}
		}
	}
	var input []config.DeviceGroup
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
		input = append(input, config.DeviceGroup{Name: strings.TrimSpace(line[:at]), DeviceIDs: ids})
	}
	groups, ids, err := config.NormalizeGroups(input)
	if err != nil {
		return c.String(400, err.Error())
	}
	next := adminSettings{Groups: groups, Cookie: a.saved.Cookie, BackupCookies: a.saved.BackupCookies}
	if value := strings.TrimSpace(r.PostForm.Get("cookie")); value != "" {
		id, err := config.SessionID(value)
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
			id, err := config.SessionID(value)
			if err != nil {
				return c.String(400, err.Error())
			}
			backups[i] = "PHPSESSID=" + id
		}
		next.BackupCookies = backups[:]
	}
	if err := config.ValidateCookies(primary, backups); err != nil {
		return c.String(400, err.Error())
	}
	if err := saveSettings(a.path, next); err != nil {
		return c.String(500, "保存失败，请检查运营配置目录的写权限")
	}
	a.primary, a.backups = primary, backups
	a.saved, a.groups, a.token, a.loaded = next, groups, rand.Text(), true
	a.Apply(groups, ids, primary, backups)
	if a.Demo {
		return c.Redirect(303, "/?saved=1#settings")
	}
	return c.Redirect(303, "/?saved=1#collection")
}
