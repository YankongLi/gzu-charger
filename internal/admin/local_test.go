package admin

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAdminPasswordIsLocalOnly(t *testing.T) {
	t.Setenv("CHARGER_ADMIN_PASSWORD_FILE", "")
	if got, err := resolveAdminPassword(true); err != nil || got != "admin" {
		t.Fatal("explicit local mode failed to select its default password")
	}
	if _, err := resolveAdminPassword(false); err == nil {
		t.Fatal("regular mode must require a password file")
	}
	file := filepath.Join(t.TempDir(), "admin-password.txt")
	t.Setenv("CHARGER_ADMIN_PASSWORD_FILE", file)
	if _, err := resolveAdminPassword(true); err == nil {
		t.Fatal("a configured but unavailable file must not fall back")
	}
	if err := os.WriteFile(file, []byte("admin\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveAdminPassword(true); err == nil {
		t.Fatal("custom passwords are still required to pass the strength check")
	}
	const custom = "test-admin-password"
	if err := os.WriteFile(file, []byte(custom+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, local := range []bool{false, true} {
		if got, err := resolveAdminPassword(local); err != nil || got != custom {
			t.Fatal("the explicit password must take priority")
		}
	}
}
