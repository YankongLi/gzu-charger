package main

import (
	"bytes"
	"net/http"
	"regexp"
	"strings"

	"github.com/labstack/echo/v5"
)

// Apple hosts the signed workflow. Do not upload unsigned files or accept a
// request-supplied navigation target.
var shortcutShareURL = regexp.MustCompile(`^https://www\.icloud\.com/shortcuts/[0-9a-fA-F]{32}$`)

const shortcutHomeLink = `<aside class="shortcut-install"><span>在 iPhone 上快速查空位</span><a href="/ios/install">添加到快捷指令</a></aside>`

const shortcutUnavailable = `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>快捷指令暂未开放 · 贵大充电</title><main><h1>快捷指令暂未开放</h1><p>暂时仍可在网页查看充电状态。</p><a href="/">返回贵大充电</a></main></html>`

type shortcutInstall string

func newShortcutInstall(configuredURL string) shortcutInstall {
	value := strings.TrimSpace(configuredURL)
	if !shortcutShareURL.MatchString(value) {
		return ""
	}
	return shortcutInstall(value)
}

func (s shortcutInstall) home(page []byte) []byte {
	var entry []byte
	if s != "" {
		entry = []byte(shortcutHomeLink)
	}
	return bytes.Replace(page, []byte("<!--icloud-install-->"), entry, 1)
}

func (s shortcutInstall) serve(c *echo.Context) error {
	if s == "" {
		return c.HTML(http.StatusServiceUnavailable, shortcutUnavailable)
	}
	return c.Redirect(http.StatusFound, string(s))
}
