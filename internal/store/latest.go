package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"gzu-charge-monitor/internal/status"
)

// Only sanitized station summaries are persisted. The primary key holds one batch.
func LoadLatest(db *sql.DB) (map[string]status.Station, int64, error) {
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS latest_batch (id INTEGER PRIMARY KEY CHECK(id=1), collected INTEGER NOT NULL, stations BLOB NOT NULL)"); err != nil {
		return nil, 0, err
	}
	if err := InitDeviceEvents(db); err != nil {
		return nil, 0, err
	}
	// A pre-event latest batch provides a replay boundary, not a device baseline.
	if _, err := db.Exec(`INSERT OR IGNORE INTO device_event_batch(id,collected)
SELECT id,collected FROM latest_batch WHERE id=1 AND collected > 0`); err != nil {
		return nil, 0, err
	}
	var collected int64
	var raw []byte
	err := db.QueryRow("SELECT collected, stations FROM latest_batch WHERE id=1").Scan(&collected, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var stations map[string]status.Station
	if err = json.Unmarshal(raw, &stations); err != nil {
		return nil, 0, err
	}

	return stations, collected, nil
}
func PersistLatest(db *sql.DB, snapshot status.Snapshot) error {
	if snapshot.Collecting || snapshot.AuthState == "unconfigured" {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if snapshot.LastCollectedAt > 0 {
		advanced, err := advanceDeviceEventBatch(tx, snapshot.LastCollectedAt)
		if err != nil || !advanced {
			return err
		}
	}
	if snapshot.AuthState == "expired" {
		if _, err := tx.Exec("DELETE FROM latest_batch WHERE id=1"); err != nil {
			return err
		}
		return tx.Commit()
	}
	stations := make(map[string]status.Station, len(snapshot.Stations))
	for _, s := range snapshot.Stations {
		stations[s.ID] = s
	}
	raw, err := json.Marshal(stations)
	if err != nil {
		return err
	}
	if snapshot.LastCollectedAt > 0 {
		if err := saveDeviceEvents(tx, snapshot.Stations, snapshot.LastCollectedAt, time.Now()); err != nil {
			return err
		}
	}
	// Accept legacy untimestamped snapshots only before a completed batch.
	if _, err := tx.Exec(`INSERT OR REPLACE INTO latest_batch(id,collected,stations)
SELECT 1,?,? WHERE ? > 0 OR NOT EXISTS (SELECT 1 FROM device_event_batch WHERE id=1)`, snapshot.LastCollectedAt, raw, snapshot.LastCollectedAt); err != nil {
		return err
	}
	return tx.Commit()
}
