package main

import (
	"context"
	"testing"
	"time"
)

func TestRecoveredBatchKeepsOriginalAgeAndUniqueDeviceTotals(t *testing.T) {
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := openStats()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	monitor := func() *Monitor {
		m, err := newMonitor(upstream, "", []string{testDevice})
		if err != nil {
			t.Fatal(err)
		}
		m.stats = db
		m.auth = "configured"
		m.groups = []DeviceGroup{{"A", m.devices}, {"B", m.devices}}
		if err = m.restoreLatest(); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := monitor()
	s, err := summarize([]byte(goodBody()), testDevice)
	if err != nil {
		t.Fatal(err)
	}
	m.cache[testDevice] = s
	snap := m.snapshot(context.Background())
	if snap.Summary.Known != 1 || snap.Summary.Free != 1 {
		t.Fatal(snap.Summary)
	}
	snap.Stations[0].QueriedAt = time.Now().Add(-time.Hour).UnixMilli()
	if err = m.persistLatest(snap); err != nil {
		t.Fatal(err)
	}
	recovered := monitor().snapshot(context.Background())
	if !recovered.Stations[0].Stale || recovered.Summary.Free != 0 || recovered.Summary.Unknown != 1 {
		t.Fatal(recovered)
	}
	if err = m.persistLatest(Snapshot{AuthState: "expired"}); err != nil {
		t.Fatal(err)
	}
	if len(monitor().cache) != 0 {
		t.Fatal("expired batch restored")
	}
}
