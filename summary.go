package main

// Count each configured device once, even when several groups share it.
type CampusSummary struct {
	Free    int `json:"free"`
	Total   int `json:"total"`
	Known   int `json:"known_devices"`
	Unknown int `json:"unknown_devices"`
}

func (s *CampusSummary) add(device Station) {
	if device.State != "ok" || device.Stale || device.Free == nil || device.Total == nil {
		s.Unknown++
		return
	}
	s.Known++
	s.Free += *device.Free
	s.Total += *device.Total
}
