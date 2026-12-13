package monitor

import (
	"context"
	"testing"
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/status"
	"gzu-charge-monitor/internal/store"
	"gzu-charge-monitor/internal/testutil"
)

func TestRecoveredBatchKeepsOriginalAgeAndUniqueDeviceTotals(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	monitor := func() *Monitor {
		m, err := newMonitor(Upstream, "", []string{testutil.Device})
		if err != nil {
			t.Fatal(err)
		}
		m.stats = db
		m.auth = "configured"
		m.groups = []config.DeviceGroup{{Name: "A", DeviceIDs: m.devices}, {Name: "B", DeviceIDs: m.devices}}
		if err = m.RestoreLatest(); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := monitor()
	s, err := summarize([]byte(testutil.GoodBody()), testutil.Device)
	if err != nil {
		t.Fatal(err)
	}
	m.cache[testutil.Device] = s
	snap := m.Snapshot(context.Background())
	if snap.Summary.Known != 1 || snap.Summary.Free != 1 {
		t.Fatal(snap.Summary)
	}
	snap.Stations[0].QueriedAt = time.Now().Add(-time.Hour).UnixMilli()
	if err = store.PersistLatest(m.stats, snap); err != nil {
		t.Fatal(err)
	}
	recovered := monitor().Snapshot(context.Background())
	if !recovered.Stations[0].Stale || recovered.Summary.Free != 0 || recovered.Summary.Unknown != 1 {
		t.Fatal(recovered)
	}
	if err = store.PersistLatest(m.stats, status.Snapshot{AuthState: "expired"}); err != nil {
		t.Fatal(err)
	}
	if len(monitor().cache) != 0 {
		t.Fatal("expired batch restored")
	}
}
