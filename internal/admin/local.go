package admin

import (
	"os"
)

const localDefaultAdminPassword = "admin"

// Set a convenience port only when explicitly using the local launcher.
func ConfigureLocalAdmin() error {
	if os.Getenv("CHARGER_ADMIN_PORT") == "" {
		return os.Setenv("CHARGER_ADMIN_PORT", "8768")
	}
	return nil
}

func resolveAdminPassword(localMode bool) (string, error) {
	if localMode && os.Getenv("CHARGER_ADMIN_PASSWORD_FILE") == "" {
		return localDefaultAdminPassword, nil
	}
	return adminPassword()
}
