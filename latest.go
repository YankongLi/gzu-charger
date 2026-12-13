package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Only sanitized station summaries are persisted. The primary key holds one batch.
func (m *Monitor) restoreLatest() error {
	if _, err := m.stats.Exec("CREATE TABLE IF NOT EXISTS latest_batch (id INTEGER PRIMARY KEY CHECK(id=1), collected INTEGER NOT NULL, stations BLOB NOT NULL)"); err != nil {
		return err
	}
	if err := initDeviceEvents(m.stats); err != nil {
		return err
	}
	// A pre-event latest batch provides a replay boundary, not a device baseline.
	if _, err := m.stats.Exec(`INSERT OR IGNORE INTO device_event_batch(id,collected)
SELECT id,collected FROM latest_batch WHERE id=1 AND collected > 0`); err != nil {
		return err
	}
	var collected int64
	var raw []byte
	err := m.stats.QueryRow("SELECT collected, stations FROM latest_batch WHERE id=1").Scan(&collected, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var stations map[string]Station
	if err = json.Unmarshal(raw, &stations); err != nil {
		return err
	}
	for _, id := range m.devices {
		if s, ok := stations[id]; ok && s.ID == id {
			// Pre-diagnostic rows have a query timestamp only for successful reads.
			if s.State == "ok" {
				s.LastSuccessAt = s.QueriedAt
				s.ConsecutiveFailures, s.FailureReason = 0, ""
			} else if !s.FailureReason.allowed() {
				s.FailureReason = ""
			}
			m.cache[id] = s
		}
	}
	if len(m.cache) > 0 {
		m.lastCollectedAt = collected
	}
	return nil
}

func (m *Monitor) persistLatest(snapshot Snapshot) error {
	if snapshot.Collecting || snapshot.AuthState == "unconfigured" {
		return nil
	}
	tx, err := m.stats.Begin()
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
	stations := make(map[string]Station, len(snapshot.Stations))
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
