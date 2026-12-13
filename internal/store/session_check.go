package store

import (
	"context"
	"database/sql"
	"time"
)

const sessionCheckSchema = `CREATE TABLE IF NOT EXISTS session_check(
 slot INTEGER PRIMARY KEY, samples INTEGER NOT NULL, issued INTEGER NOT NULL, changed INTEGER NOT NULL,
 first_at INTEGER NOT NULL, last_at INTEGER NOT NULL, changed_at INTEGER NOT NULL)`

// Only classifications and timestamps are persisted.
func ObserveSession(ctx context.Context, db *sql.DB, slot, issued, changed int, at, changedAt int64) error {
	_, err := db.ExecContext(ctx, `INSERT INTO session_check(slot,samples,issued,changed,first_at,last_at,changed_at)
 VALUES(?,1,?,?,?,?,?) ON CONFLICT(slot) DO UPDATE SET samples=samples+1,issued=issued+excluded.issued,
 changed=changed+excluded.changed,last_at=excluded.last_at,changed_at=max(changed_at,excluded.changed_at)`, slot, issued, changed, at, at, changedAt)
	return err
}

type SessionCheck struct {
	Slot, Samples, Issued, Changed int
	First, Last, LastChange        string
}

func checkTime(ms int64) string {
	if ms == 0 {
		return "—"
	}
	return time.UnixMilli(ms).In(Beijing).Format("01-02 15:04:05")
}
func ReadSessionChecks(ctx context.Context, db *sql.DB) ([]SessionCheck, error) {
	checks := make([]SessionCheck, 3)
	for i := range checks {
		checks[i] = SessionCheck{Slot: i + 1, First: "—", Last: "—", LastChange: "—"}
	}
	rows, err := db.QueryContext(ctx, "SELECT slot,samples,issued,changed,first_at,last_at,changed_at FROM session_check WHERE slot BETWEEN 1 AND 3")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c SessionCheck
		var first, last, change int64
		if err := rows.Scan(&c.Slot, &c.Samples, &c.Issued, &c.Changed, &first, &last, &change); err != nil {
			return nil, err
		}
		c.First, c.Last, c.LastChange = checkTime(first), checkTime(last), checkTime(change)
		checks[c.Slot-1] = c
	}
	return checks, rows.Err()
}
