// Package web embeds the original public page and the admin assets.
package web

import (
	_ "embed"
)

//go:embed index.html
var Index []byte

//go:embed traffic.html
var TrafficHTML string

//go:embed traffic.js
var TrafficJS []byte
