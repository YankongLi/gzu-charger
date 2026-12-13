package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
func TestYAMLConfigAndPriority(t *testing.T) {
	p := writeConfig(t, "cookie: 'PHPSESSID="+newSession+"'\nlisten_addr: '127.0.0.1:8877'\ndevice_ids:\n  - '1489017519'\n")
	env := func(k string) string {
		if k == "CHARGER_COOKIE" {
			return "PHPSESSID=" + oldSession
		}
		return ""
	}
	cfg, err := loadStartupConfig(env, []string{"--config", p})
	if err != nil || cfg.Cookie != "PHPSESSID="+newSession || cfg.Addr != "127.0.0.1:8877" || len(cfg.Devices) != 1 {
		t.Fatalf("配置加载错误: %v", err)
	}
	p = writeConfig(t, "cookie: ''\n")
	cfg, err = loadStartupConfig(env, []string{"--config", p})
	if err != nil || cfg.Cookie != "" {
		t.Fatal("显式空Cookie应覆盖旧环境变量")
	}
}
func TestYAMLValidationDoesNotLeakCookie(t *testing.T) {
	for _, body := range []string{
		"cookie: [PHPSESSID=" + oldSession + "]\n",
		"cookie: ''\nunknown: 'PHPSESSID=" + oldSession + "'\n",
		"cookie: ''\ncookie: 'PHPSESSID=" + oldSession + "'\n",
		"device_ids: []\n",
		"device_ids: ['../../bad']\n",
		"cookie: ''\n---\ncookie: 'PHPSESSID=" + oldSession + "'\n",
		"cookie: 'invalid'\n",
	} {
		p := writeConfig(t, body)
		_, err := loadStartupConfig(func(string) string { return "" }, []string{"--config", p})
		if err == nil {
			t.Fatal("应拒绝无效配置")
		}
		if strings.Contains(err.Error(), oldSession) {
			t.Fatal("配置错误不应包含敏感值")
		}
	}
}
func TestConfigPathAndLegacyFallback(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	env := func(k string) string {
		if k == "CHARGER_COOKIE" {
			return "PHPSESSID=" + oldSession
		}
		return ""
	}
	cfg, err := loadYAMLConfig(missing, false, env)
	if err != nil || cfg.Cookie != "PHPSESSID="+oldSession {
		t.Fatal("默认文件缺失应兼容环境变量")
	}
	if _, err = loadYAMLConfig(missing, true, env); err == nil {
		t.Fatal("显式路径不存在应报错")
	}
	p := writeConfig(t, "cookie: ''\n")
	cfg, err = loadStartupConfig(func(k string) string {
		if k == "CHARGER_CONFIG" {
			return p
		}
		return ""
	}, nil)
	if err != nil || cfg.Cookie != "" {
		t.Fatal("CHARGER_CONFIG未生效")
	}
}
