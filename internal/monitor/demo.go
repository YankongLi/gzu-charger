package monitor

import (
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
)

// ApplyDemoGroups updates the isolated fixture without starting a collector.
func (m *Monitor) ApplyDemoGroups(groups []config.DeviceGroup, ids []string, _ string, _ [2]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.groupVersion++
	m.statusRevision++
	m.groups = groups
	m.devices = ids
}

// SeedDemo publishes a simulated observation using the regular cache protocol.
func (m *Monitor) SeedDemo(round int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auth = "valid"
	m.lastCollectedAt = time.Now().UnixMilli()
	for i, id := range m.devices {
		available := i%4 + 1
		if i == 3 {
			available = round % 2
		}
		total := 10
		s := status.Station{ID: id, State: "ok", QueriedAt: m.lastCollectedAt, Free: &available, Total: &total}
		for j := 0; j < total; j++ {
			code := 2
			if j < available {
				code = 0
			}
			s.Ports = append(s.Ports, status.Port{Number: j + 1, Status: code, Label: labels[code]})
		}
		if i == 1 {
			s = status.Station{ID: id, State: "error", Message: "测试设备离线", Issue: status.IssueOffline}
		}
		m.cache[id] = withDiagnostics(s, m.cache[id])
	}

	m.statusRevision++
}
