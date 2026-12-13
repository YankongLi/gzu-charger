package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
)

const (
	deviceEventRetention = 30 * 24 * time.Hour
	deviceEventRowCap    = 10000
	deviceEventReadLimit = 100
)

const deviceEventSchema = `
CREATE TABLE IF NOT EXISTS device_event_batch (
 id INTEGER PRIMARY KEY CHECK(id=1), collected INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS device_event_head (
 device_id TEXT PRIMARY KEY, state TEXT NOT NULL CHECK(state IN ('ok','error')), reason TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS device_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 device_id TEXT NOT NULL, observed_at INTEGER NOT NULL,
 from_state TEXT NOT NULL CHECK(from_state IN ('ok','error')), from_reason TEXT NOT NULL,
 to_state TEXT NOT NULL CHECK(to_state IN ('ok','error')), to_reason TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS device_events_newest ON device_events(observed_at DESC,id DESC);
`

func InitDeviceEvents(db *sql.DB) error {
	_, err := db.Exec(deviceEventSchema)
	return err
}

type DeviceEvent struct {
	ID         int64                `json:"id"`
	DeviceID   string               `json:"device_id"`
	ObservedAt int64                `json:"observed_at"`
	FromState  string               `json:"from_state"`
	FromReason status.FailureReason `json:"from_reason"`
	ToState    string               `json:"to_state"`
	ToReason   status.FailureReason `json:"to_reason"`
}

// The watermark covers the whole batch, including devices not attempted in it.
// It survives expiry of latest_batch and is independent of history retention.
func advanceDeviceEventBatch(tx *sql.Tx, collected int64) (bool, error) {
	result, err := tx.Exec(`INSERT INTO device_event_batch(id,collected) VALUES(1,?)
ON CONFLICT(id) DO UPDATE SET collected=excluded.collected WHERE excluded.collected > device_event_batch.collected`, collected)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n != 0, err
}

func saveDeviceEvents(tx *sql.Tx, stations []status.Station, collected int64, now time.Time) error {
	seen := make(map[string]struct{}, len(stations))
	changed := false
	for _, station := range stations {
		// Cached is set even on a fresh batch snapshot. Stale, on the other
		// hand, is not a new observation, and placeholders must not move heads.
		if station.Stale || !config.ValidDeviceID(station.ID) || (station.State != "ok" && station.State != "error") {
			continue
		}
		if _, ok := seen[station.ID]; ok {
			continue
		}
		seen[station.ID] = struct{}{}
		var reason status.FailureReason
		if station.State == "error" {
			reason = station.FailureReason
			if !reason.Allowed() {
				reason = status.UnknownFailure
			}
		}
		var previousState string
		var previousReason status.FailureReason
		err := tx.QueryRow(`SELECT state,reason FROM device_event_head WHERE device_id=?`, station.ID).Scan(&previousState, &previousReason)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// First attempted observation is a baseline, not an alert.
			_, err = tx.Exec(`INSERT INTO device_event_head(device_id,state,reason) VALUES(?,?,?)`, station.ID, station.State, reason)
		case err != nil:
			return err
		case previousState == station.State && previousReason == reason:
			continue
		default:
			if _, err = tx.Exec(`INSERT INTO device_events(device_id,observed_at,from_state,from_reason,to_state,to_reason) VALUES(?,?,?,?,?,?)`,
				station.ID, collected, previousState, previousReason, station.State, reason); err != nil {
				return err
			}
			_, err = tx.Exec(`UPDATE device_event_head SET state=?,reason=? WHERE device_id=?`, station.State, reason, station.ID)
			changed = true
		}
		if err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM device_events WHERE observed_at < ?`, deviceEventCutoff(now)); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	_, err := tx.Exec(`DELETE FROM device_events WHERE (observed_at,id) <= (
 SELECT observed_at,id FROM device_events ORDER BY observed_at DESC,id DESC LIMIT 1 OFFSET ?
)`, deviceEventRowCap)
	return err
}

func deviceEventCutoff(now time.Time) int64 {
	return now.Add(-deviceEventRetention).UnixMilli()
}

func ReadDeviceEvents(ctx context.Context, db *sql.DB, now time.Time) ([]DeviceEvent, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,device_id,observed_at,from_state,from_reason,to_state,to_reason
FROM device_events WHERE observed_at >= ? ORDER BY observed_at DESC,id DESC LIMIT ?`, deviceEventCutoff(now), deviceEventReadLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]DeviceEvent, 0)
	for rows.Next() {
		var event DeviceEvent
		if err := rows.Scan(&event.ID, &event.DeviceID, &event.ObservedAt, &event.FromState, &event.FromReason, &event.ToState, &event.ToReason); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}
