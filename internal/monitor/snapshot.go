package monitor

import (
	"context"
	"time"

	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/store"
)

// Snapshot only copies memory. No cache miss, stale entry, or request can trigger I/O.
func (m *Monitor) Snapshot(_ context.Context) status.Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(time.Now())
}

func (m *Monitor) snapshotLocked(now time.Time) status.Snapshot {
	result := status.Snapshot{AuthState: m.auth, RefreshMinSeconds: int(m.refreshMin.Seconds()), RefreshMaxSeconds: int(m.refreshMax.Seconds()), LastCollectedAt: m.lastCollectedAt, NextRefreshAt: m.nextRefreshAt, Collecting: m.collecting, Stations: make([]status.Station, 0, len(m.devices)), Groups: make([]status.GroupSnapshot, 0, len(m.groups))}
	byID := make(map[string]status.Station, len(m.devices))
	for _, id := range m.devices {
		if _, exists := byID[id]; exists {
			continue
		}
		station := status.Station{ID: id, State: "pending", Message: "等待后台首次采集", Cached: true}
		if m.auth == "unconfigured" {
			station.State = "unconfigured"
			station.Message = "等待管理员填写config.yaml并重启"
		} else if m.auth == "expired" {
			station.State = "expired"
			station.Message = "登录失效，等待管理员更新配置并重启"
		} else if cached, ok := m.cache[id]; ok {
			station = cached
			station.Cached = true
			station.Stale = station.State == "ok" && !stationFresh(station, now, m.refreshMax)
		}
		byID[id] = station
		result.Stations = append(result.Stations, station)
		result.Summary.Add(station)
	}
	for _, group := range m.groups {
		view := status.GroupSnapshot{Name: group.Name, Stations: make([]status.Station, 0, len(group.DeviceIDs))}
		for _, id := range group.DeviceIDs {
			station, ok := byID[id]
			if !ok {
				continue
			}
			view.Stations = append(view.Stations, station)
			if station.State == "ok" && !station.Stale && station.Free != nil && station.Total != nil {
				view.KnownDevices++
				view.Free += *station.Free
				view.Total += *station.Total
			} else {
				view.UnknownDevices++
			}
		}
		result.Groups = append(result.Groups, view)
	}
	return result
}

func (m *Monitor) RestoreLatest() error {
	stations, collected, err := store.LoadLatest(m.stats)
	if err != nil || stations == nil {
		return err
	}
	for _, id := range m.devices {
		if s, ok := stations[id]; ok && s.ID == id {
			// Pre-diagnostic rows have a query timestamp only for successful reads.
			if s.State == "ok" {
				s.LastSuccessAt = s.QueriedAt
				s.ConsecutiveFailures, s.FailureReason = 0, ""
			} else if !s.FailureReason.Allowed() {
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
