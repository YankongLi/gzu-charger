package config

import (
	"errors"
	"regexp"
	"strings"
)

var sessionPattern = regexp.MustCompile(`^[A-Za-z0-9,-]{16,128}$`)

func SessionID(raw string) (string, error) {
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

func ValidateCookies(primary string, backups [2]string) error {
	seen := make(map[string]bool)
	for _, raw := range []string{primary, backups[0], backups[1]} {
		if raw == "" {
			continue
		}
		id, err := SessionID(raw)
		if err != nil {
			return err
		}
		if seen[id] {
			return errors.New("不同槽位不能使用相同的平台会话")
		}
		seen[id] = true
	}
	return nil
}
