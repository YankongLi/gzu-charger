// Package store persists station snapshots, history and usage statistics in SQLite.
package store

import (
	"context"
	"database/sql"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

var Beijing = time.FixedZone("Asia/Shanghai", 8*3600)

func Open() (*sql.DB, error) {
	path := os.Getenv("CHARGER_STATS_DB")
	if path == "" {
		path = "visits.sqlite"
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(sessionCheckSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS hourly(name TEXT NOT NULL,hour INTEGER NOT NULL,free INTEGER NOT NULL,total INTEGER NOT NULL,PRIMARY KEY(name,hour)) WITHOUT ROWID"); err != nil {
		db.Close()
		return nil, err
	}
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS daily_visits(day TEXT NOT NULL, visitor TEXT NOT NULL, PRIMARY KEY(day,visitor)) WITHOUT ROWID")
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func RecordVisit(ctx context.Context, db *sql.DB, day, id string) error {
	_, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO daily_visits(day,visitor) VALUES(?,?)", day, id)
	return err
}

func VisitCount(ctx context.Context, db *sql.DB, day string) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM daily_visits WHERE day=?", day).Scan(&count)
	return count, err
}
