// Package status defines the shared, credential-free view of charging stations.
package status

type Port struct {
	Number int    `json:"number"`
	Status int    `json:"status"`
	Label  string `json:"label"`
}
type Station struct {
	ID                  string        `json:"id"`
	Name                string        `json:"name,omitempty"`
	State               string        `json:"state"`
	Message             string        `json:"message,omitempty"`
	Total               *int          `json:"total,omitempty"`
	Free                *int          `json:"free,omitempty"`
	Ports               []Port        `json:"ports,omitempty"`
	QueriedAt           int64         `json:"queried_at,omitempty"`
	LastSuccessAt       int64         `json:"last_success_at,omitempty"`
	ConsecutiveFailures uint64        `json:"consecutive_failures"`
	FailureReason       FailureReason `json:"failure_reason,omitempty"`
	Cached              bool          `json:"cached"`
	Stale               bool          `json:"stale"`
	Issue               Issue         `json:"-"`
}
type GroupSnapshot struct {
	Name           string    `json:"name"`
	Stations       []Station `json:"stations"`
	Free           int       `json:"free"`
	Total          int       `json:"total"`
	KnownDevices   int       `json:"known_devices"`
	UnknownDevices int       `json:"unknown_devices"`
}
type Snapshot struct {
	Summary           CampusSummary   `json:"summary"`
	Stations          []Station       `json:"stations"`
	Groups            []GroupSnapshot `json:"groups"`
	AuthState         string          `json:"auth_state"`
	RefreshMinSeconds int             `json:"refresh_min_seconds"`
	RefreshMaxSeconds int             `json:"refresh_max_seconds"`
	LastCollectedAt   int64           `json:"last_collected_at,omitempty"`
	NextRefreshAt     int64           `json:"next_refresh_at,omitempty"`
	Collecting        bool            `json:"collecting"`
}

type Readiness struct {
	State           string `json:"state"`
	Auth            string `json:"auth"`
	Fresh           int    `json:"fresh_devices"`
	Unknown         int    `json:"unknown_devices"`
	Total           int    `json:"total_devices"`
	MinPercent      int    `json:"min_percent"`
	LastCollectedAt int64  `json:"last_collected_at"`
}

// Count each configured device once, even when several groups share it.
type CampusSummary struct {
	Free    int `json:"free"`
	Total   int `json:"total"`
	Known   int `json:"known_devices"`
	Unknown int `json:"unknown_devices"`
}

func (s *CampusSummary) Add(device Station) {
	if device.State != "ok" || device.Stale || device.Free == nil || device.Total == nil {
		s.Unknown++
		return
	}
	s.Known++
	s.Free += *device.Free
	s.Total += *device.Total
}
