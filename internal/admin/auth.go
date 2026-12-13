package admin

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
)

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
