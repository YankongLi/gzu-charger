package store

import (
	"context"
	"database/sql"
	"time"

	"gzu-charge-monitor/internal/status"
)

// Store the last complete observation in each hour, excluding partially known groups.
func SaveHistory(db *sql.DB, s status.Snapshot) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hour := s.LastCollectedAt / 3600000
	for _, g := range s.Groups {
		if g.KnownDevices == 0 || g.UnknownDevices != 0 {
			continue
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO hourly VALUES(?,?,?,?)", g.Name, hour, g.Free, g.Total); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM hourly WHERE hour<=?", hour-168); err != nil {
		return err
	}
	return tx.Commit()
}

func History(ctx context.Context, db *sql.DB, name string) ([][3]int64, error) {
	rows, err := db.QueryContext(ctx, "SELECT hour,free,total FROM hourly WHERE name=? AND hour>? ORDER BY hour", name, time.Now().Unix()/3600-168)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := make([][3]int64, 0)
	for rows.Next() {
		var p [3]int64
		if err = rows.Scan(&p[0], &p[1], &p[2]); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return points, nil
}
