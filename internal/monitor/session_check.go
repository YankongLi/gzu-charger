package monitor

import (
	"context"
	"database/sql"
	"net/http"

	"gzu-charge-monitor/internal/store"
)

func effectiveSession(cookies []*http.Cookie) string {
	for _, cookie := range cookies {
		if cookie.Name == "PHPSESSID" {
			return cookie.Value
		}
	}
	return ""
}

// Only the classifications and timestamps leave this function.
func recordSession(ctx context.Context, db *sql.DB, slot int, before, after string, headers []*http.Cookie, at int64) error {
	issued, changed := 0, 0
	var changedAt int64
	for _, cookie := range headers {
		if cookie.Name != "PHPSESSID" {
			continue
		}
		issued = 1
		if before != "" && after != "" && before != after && cookie.Value == after && cookie.MaxAge >= 0 {
			changed = 1
			changedAt = at
		}
	}

	return store.ObserveSession(ctx, db, slot, issued, changed, at, changedAt)
}
