// Package testutil provides offline fixtures shared across package tests.
package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

const Device = "1489017519"
const OldSession = "aaaaaaaaaaaaaaaaaaaaaaaa"
const NewSession = "bbbbbbbbbbbbbbbbbbbbbbbb"

func GoodBody() string {
	return `{"code":1,"data":{"equipment_num":"1489017519","equipment_name":"测试设备","port_count":3,"port_status":[2,0,4],"port_status_info":[{"order_num":"PRIVATE_ORDER"}],"service_phone":"PRIVATE_PHONE"}}`
}

func WriteConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
