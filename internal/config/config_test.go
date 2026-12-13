package config

import (
	"path/filepath"
	"strings"
	"testing"

	"gzu-charge-monitor/internal/testutil"
)

func TestYAMLConfigAndPriority(t *testing.T) {
	p := testutil.WriteConfig(t, "cookie: 'PHPSESSID="+testutil.NewSession+"'\nlisten_addr: '127.0.0.1:8877'\ndevice_ids:\n  - '1489017519'\n")
	env := func(k string) string {
		if k == "CHARGER_COOKIE" {
			return "PHPSESSID=" + testutil.OldSession
		}
		return ""
	}
	cfg, err := Load(env, []string{"--config", p})
	if err != nil || cfg.Cookie != "PHPSESSID="+testutil.NewSession || cfg.Addr != "127.0.0.1:8877" || len(cfg.Devices) != 1 {
		t.Fatalf("配置加载错误: %v", err)
	}
	p = testutil.WriteConfig(t, "cookie: ''\n")
	cfg, err = Load(env, []string{"--config", p})
	if err != nil || cfg.Cookie != "" {
		t.Fatal("显式空Cookie应覆盖旧环境变量")
	}
}
func TestYAMLValidationDoesNotLeakCookie(t *testing.T) {
	for _, body := range []string{
		"cookie: [PHPSESSID=" + testutil.OldSession + "]\n",
		"cookie: ''\nunknown: 'PHPSESSID=" + testutil.OldSession + "'\n",
		"cookie: ''\ncookie: 'PHPSESSID=" + testutil.OldSession + "'\n",
		"device_ids: []\n",
		"device_ids: ['../../bad']\n",
		"cookie: ''\n---\ncookie: 'PHPSESSID=" + testutil.OldSession + "'\n",
		"cookie: 'invalid'\n",
	} {
		p := testutil.WriteConfig(t, body)
		_, err := Load(func(string) string { return "" }, []string{"--config", p})
		if err == nil {
			t.Fatal("应拒绝无效配置")
		}
		if strings.Contains(err.Error(), testutil.OldSession) {
			t.Fatal("配置错误不应包含敏感值")
		}
	}
}
func TestConfigPathAndLegacyFallback(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	env := func(k string) string {
		if k == "CHARGER_COOKIE" {
			return "PHPSESSID=" + testutil.OldSession
		}
		return ""
	}
	cfg, err := loadYAMLConfig(missing, false, env)
	if err != nil || cfg.Cookie != "PHPSESSID="+testutil.OldSession {
		t.Fatal("默认文件缺失应兼容环境变量")
	}
	if _, err = loadYAMLConfig(missing, true, env); err == nil {
		t.Fatal("显式路径不存在应报错")
	}
	p := testutil.WriteConfig(t, "cookie: ''\n")
	cfg, err = Load(func(k string) string {
		if k == "CHARGER_CONFIG" {
			return p
		}
		return ""
	}, nil)
	if err != nil || cfg.Cookie != "" {
		t.Fatal("CHARGER_CONFIG未生效")
	}
}

func TestConfigEnvironmentAndSession(t *testing.T) {
	env := map[string]string{"CHARGER_COOKIE": "PHPSESSID=" + testutil.OldSession, "CHARGER_DEVICE_IDS": testutil.Device + "," + testutil.Device + ",1122416766"}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil || len(cfg.Devices) != 2 || cfg.Addr != "127.0.0.1:8767" {
		t.Fatalf("配置读取失败: %v", err)
	}
	id, err := SessionID("Cookie: extra=x; PHPSESSID=" + testutil.OldSession + "; other=y")
	if err != nil || id != testutil.OldSession {
		t.Fatal("会话提取失败")
	}
	_, err = SessionID("not-a-cookie")
	if err == nil {
		t.Fatal("应拒绝无效会话")
	}
	env["CHARGER_ADDR"] = "0.0.0.0:8767"
	if cfg, err = loadConfig(func(k string) string { return env[k] }); err != nil || cfg.Addr != env["CHARGER_ADDR"] {
		t.Fatal("显式设置的部署监听地址应生效")
	}
}

func TestRefreshIntervalConfiguration(t *testing.T) {
	for _, seconds := range []string{"0", "-1", "29", "3601", "bad"} {
		if _, err := loadConfig(func(k string) string {
			if k == "CHARGER_REFRESH_INTERVAL_SECONDS" {
				return seconds
			}
			return ""
		}); err == nil {
			t.Fatal("应拒绝无效间隔")
		}
	}
	path := testutil.WriteConfig(t, "cookie: ''\nrefresh_interval_seconds: 120\n")
	cfg, err := Load(func(string) string { return "" }, []string{"--config", path})
	if err != nil || cfg.RefreshIntervalSeconds != 120 {
		t.Fatalf("YAML间隔未生效: %v", err)
	}
}

func TestInvalidGroupAndRangeConfig(t *testing.T) {
	for _, text := range []string{
		"groups: []\n",
		"groups:\n - name: A\n   device_ids: []\n",
		"groups:\n - name: A\n   device_ids: ['1489017519']\n - name: A\n   device_ids: ['1122416766']\n",
		"refresh_min_seconds: 120\nrefresh_max_seconds: 60\n",
		"refresh_min_seconds: 0\n",
	} {
		p := testutil.WriteConfig(t, text)
		if _, err := Load(func(string) string { return "" }, []string{"--config", p}); err == nil {
			t.Fatal("应拒绝无效分组或范围")
		}
	}
}

func TestReliabilityReadyThresholdValidation(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"", 80}, {" 71 ", 71}, {"100", 100}, {"0", 0}, {"101", 0}, {"not-a-percent", 0},
	} {
		n, err := LoadReadyMinPercent(func(string) string { return tc.raw })
		if n != tc.want || (err != nil) != (tc.want == 0) {
			t.Fatalf("threshold for %q: %d %v", tc.raw, n, err)
		}
	}
}

func TestRoundTimeoutConfiguration(t *testing.T) {
	for raw, want := range map[string]int{"": 30, "1": 1, " 75 ": 75, "3600": 3600, "0": 0, "-1": 0, "3601": 0, "1.5": 0} {
		cfg, err := loadConfig(func(key string) string {
			if key == "CHARGER_ROUND_TIMEOUT_SECONDS" {
				return raw
			}
			return ""
		})
		if cfg.RoundTimeoutSeconds != want || (err == nil) != (want > 0) {
			t.Errorf("round timeout %q: got %d, %v", raw, cfg.RoundTimeoutSeconds, err)
		}
	}
}
