package main

import (
	"errors"
	"go.yaml.in/yaml/v3"
	"io"
	"os"
	"strconv"
	"strings"
)

type yamlConfig struct {
	BackupCookies          []string         `yaml:"backup_cookies"`
	Places                 map[string]Place `yaml:"places"`
	Cookie                 *string          `yaml:"cookie"`
	DeviceIDs              *[]string        `yaml:"device_ids"`
	Groups                 *[]DeviceGroup   `yaml:"groups"`
	ListenAddr             *string          `yaml:"listen_addr"`
	RefreshIntervalSeconds *int             `yaml:"refresh_interval_seconds"` // Legacy fixed interval.
	RefreshMinSeconds      *int             `yaml:"refresh_min_seconds"`
	RefreshMaxSeconds      *int             `yaml:"refresh_max_seconds"`
}

func loadStartupConfig(getenv func(string) string, args []string) (Config, error) {
	path := strings.TrimSpace(getenv("CHARGER_CONFIG"))
	explicit := path != ""
	if len(args) > 0 {
		if len(args) != 2 || (args[0] != "--config" && args[0] != "-config") || strings.TrimSpace(args[1]) == "" {
			return Config{}, errors.New("用法：charger [--config config.yaml]")
		}
		path = args[1]
		explicit = true
	}
	if path == "" {
		path = "config.yaml"
	}
	return loadYAMLConfig(path, explicit, getenv)
}
func normalizeGroups(groups []DeviceGroup) ([]DeviceGroup, []string, error) {
	if len(groups) == 0 || len(groups) > 20 {
		return nil, nil, errors.New("groups需要1至20个分组")
	}
	normalized := make([]DeviceGroup, 0, len(groups))
	ids := []string{}
	names, seen := map[string]bool{}, map[string]bool{}
	for _, group := range groups {
		name := strings.TrimSpace(group.Name)
		if name == "" || len([]rune(name)) > 80 || names[name] {
			return nil, nil, errors.New("分组名不能为空、重复或超过80字")
		}
		names[name] = true
		if len(group.DeviceIDs) == 0 {
			return nil, nil, errors.New("每组至少需要一个设备")
		}
		g := DeviceGroup{Name: name}
		local := map[string]bool{}
		for _, id := range group.DeviceIDs {
			if !devicePattern.MatchString(id) {
				return nil, nil, errors.New("分组中存在无效设备编号")
			}
			if !local[id] {
				g.DeviceIDs = append(g.DeviceIDs, id)
				local[id] = true
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		normalized = append(normalized, g)
	}
	if len(ids) > 100 {
		return nil, nil, errors.New("最多配置100台不同设备")
	}
	return normalized, ids, nil
}
func loadYAMLConfig(path string, required bool, getenv func(string) string) (Config, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) && !required {
		return loadConfig(getenv)
	}
	if err != nil {
		return Config{}, errors.New("无法读取配置文件，请检查路径和权限")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > 65536 {
		return Config{}, errors.New("配置文件不可读取或超过64KB")
	}
	dec := yaml.NewDecoder(io.LimitReader(file, 65537))
	dec.KnownFields(true)
	var raw yamlConfig
	if err := dec.Decode(&raw); err != nil {
		return Config{}, errors.New("config.yaml格式错误，请检查缩进、引号、重复键及字段名")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, errors.New("配置文件只允许一个YAML文档")
	}
	var groups []DeviceGroup
	var ids []string
	if raw.Groups != nil {
		groups, ids, err = normalizeGroups(*raw.Groups)
		if err != nil {
			return Config{}, err
		}
	} else if raw.DeviceIDs != nil {
		if len(*raw.DeviceIDs) == 0 || len(*raw.DeviceIDs) > 100 {
			return Config{}, errors.New("device_ids需要1至100台设备")
		}
		for _, id := range *raw.DeviceIDs {
			if !devicePattern.MatchString(id) {
				return Config{}, errors.New("device_ids格式错误")
			}
		}
		ids = *raw.DeviceIDs
	}
	if raw.ListenAddr != nil && strings.TrimSpace(*raw.ListenAddr) == "" {
		return Config{}, errors.New("listen_addr不能为空")
	}
	value := func(name string) string {
		switch name {
		case "CHARGER_COOKIE":
			if raw.Cookie != nil {
				return *raw.Cookie
			}
		case "CHARGER_ADDR":
			if raw.ListenAddr != nil {
				return *raw.ListenAddr
			}
		case "CHARGER_DEVICE_IDS":
			if ids != nil {
				return strings.Join(ids, ",")
			}
		case "CHARGER_REFRESH_INTERVAL_SECONDS":
			if raw.RefreshIntervalSeconds != nil {
				return strconv.Itoa(*raw.RefreshIntervalSeconds)
			}
		}
		return getenv(name)
	}
	cfg, err := loadConfig(value)
	if err != nil {
		return cfg, err
	}
	if raw.RefreshMinSeconds != nil {
		cfg.RefreshMinSeconds = *raw.RefreshMinSeconds
	}
	if raw.RefreshMaxSeconds != nil {
		cfg.RefreshMaxSeconds = *raw.RefreshMaxSeconds
	}
	if cfg.RefreshMinSeconds < 30 || cfg.RefreshMaxSeconds > 3600 || cfg.RefreshMinSeconds > cfg.RefreshMaxSeconds {
		return Config{}, errors.New("后台随机间隔需满足30≤最小秒数≤最大秒数≤3600")
	}
	if groups != nil {
		cfg.Groups = groups
	}
	cfg.Places = raw.Places
	for name, p := range cfg.Places {
		found := false
		for _, g := range cfg.Groups {
			if g.Name == name {
				found = true
				break
			}
		}
		if !found || (p.Lat == nil) != (p.Lon == nil) || (p.Lat != nil && !(*p.Lat >= -90 && *p.Lat <= 90 && *p.Lon >= -180 && *p.Lon <= 180)) {
			return Config{}, errors.New("places 需要现有分组名及成对有效的 WGS84 经纬度")
		}
	}
	if len(raw.BackupCookies) > 2 {
		return Config{}, errors.New("除第一组外最多再配置两组 Cookie")
	}
	copy(cfg.BackupCookies[:], raw.BackupCookies)
	if err := validateCookies(cfg.Cookie, cfg.BackupCookies); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
