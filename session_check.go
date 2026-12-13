package main

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

const sessionCheckSchema = `CREATE TABLE IF NOT EXISTS session_check(
 slot INTEGER PRIMARY KEY, samples INTEGER NOT NULL, issued INTEGER NOT NULL, changed INTEGER NOT NULL,
 first_at INTEGER NOT NULL, last_at INTEGER NOT NULL, changed_at INTEGER NOT NULL)`

func effectiveSession(cookies []*http.Cookie) string {
	for _, cookie := range cookies {
		if cookie.Name == "PHPSESSID" {
			return cookie.Value
		}
	}
	return ""
}

// Only the classifications and timestamps leave this function.
func observeSession(ctx context.Context, db *sql.DB, slot int, before, after string, headers []*http.Cookie, at int64) error {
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
	_, err := db.ExecContext(ctx, `INSERT INTO session_check(slot,samples,issued,changed,first_at,last_at,changed_at)
 VALUES(?,1,?,?,?,?,?) ON CONFLICT(slot) DO UPDATE SET samples=samples+1,issued=issued+excluded.issued,
 changed=changed+excluded.changed,last_at=excluded.last_at,changed_at=max(changed_at,excluded.changed_at)`, slot, issued, changed, at, at, changedAt)
	return err
}

type sessionCheck struct {
	Slot, Samples, Issued, Changed int
	First, Last, LastChange        string
}

func checkTime(ms int64) string {
	if ms == 0 {
		return "—"
	}
	return time.UnixMilli(ms).In(beijing).Format("01-02 15:04:05")
}
func readSessionChecks(ctx context.Context, db *sql.DB) ([]sessionCheck, error) {
	checks := make([]sessionCheck, 3)
	for i := range checks {
		checks[i] = sessionCheck{Slot: i + 1, First: "—", Last: "—", LastChange: "—"}
	}
	rows, err := db.QueryContext(ctx, "SELECT slot,samples,issued,changed,first_at,last_at,changed_at FROM session_check WHERE slot BETWEEN 1 AND 3")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c sessionCheck
		var first, last, change int64
		if err := rows.Scan(&c.Slot, &c.Samples, &c.Issued, &c.Changed, &first, &last, &change); err != nil {
			return nil, err
		}
		c.First, c.Last, c.LastChange = checkTime(first), checkTime(last), checkTime(change)
		checks[c.Slot-1] = c
	}
	return checks, rows.Err()
}
