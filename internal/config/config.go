// Package config loads and validates startup settings and device groups.
package config

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

type DeviceGroup struct {
	Name      string   `yaml:"name" json:"name"`
	DeviceIDs []string `yaml:"device_ids" json:"device_ids"`
}

type Place struct {
	Campus   string   `yaml:"campus" json:"campus"`
	Provider string   `yaml:"provider" json:"provider"`
	Lat      *float64 `yaml:"latitude" json:"latitude,omitempty"`
	Lon      *float64 `yaml:"longitude" json:"longitude,omitempty"`
}

var devicePattern = regexp.MustCompile(`^[0-9]{6,20}$`)

func ValidDeviceID(id string) bool { return devicePattern.MatchString(id) }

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
	readyMinPercent, err := LoadReadyMinPercent(getenv)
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
		if !ValidDeviceID(id) {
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

const DefaultReadyMinPercent = 80

func LoadReadyMinPercent(getenv func(string) string) (int, error) {
	raw := strings.TrimSpace(getenv("CHARGER_READY_MIN_PERCENT"))
	if raw == "" {
		return DefaultReadyMinPercent, nil
	}
	percent, err := strconv.Atoi(raw)
	if err != nil || percent < 1 || percent > 100 {
		return 0, errors.New("CHARGER_READY_MIN_PERCENT 必须为 1 至 100 的整数")
	}
	return percent, nil
}

const DefaultRoundTimeoutSeconds = 30

func loadRoundTimeoutSeconds(getenv func(string) string) (int, error) {
	raw := strings.TrimSpace(getenv("CHARGER_ROUND_TIMEOUT_SECONDS"))
	if raw == "" {
		return DefaultRoundTimeoutSeconds, nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 1 || seconds > 3600 {
		return 0, errors.New("CHARGER_ROUND_TIMEOUT_SECONDS 必须为 1 至 3600 的整数")
	}
	return seconds, nil
}
