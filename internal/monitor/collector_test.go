package monitor

import (
	"net/http"
	"testing"
	"time"

	"gzu-charge-monitor/internal/config"
	"gzu-charge-monitor/internal/testutil"
)

func TestApplyGroupsPreservesRotatedSession(t *testing.T) {
	received := make(chan string, 4)
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("PHPSESSID")
		if err != nil {
			t.Error(err)
			return
		}
		received <- c.Value
		http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: testutil.NewSession, Path: "/"})
		w.Write([]byte(testutil.GoodBody()))
	})
	cfg := config.Config{Cookie: "PHPSESSID=" + testutil.OldSession}
	worker := NewCollector(t.Context(), m, cfg)
	defer worker.Stop()
	await := func(want string) {
		t.Helper()
		select {
		case got := <-received:
			if got != want {
				t.Fatal("unexpected session")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("collection did not start")
		}
	}
	await(testutil.OldSession)
	deadline := time.Now().Add(2 * time.Second)
	for m.Snapshot(t.Context()).Summary.Known == 0 {
		if time.Now().After(deadline) {
			t.Fatal("first batch not published")
		}
		time.Sleep(time.Millisecond)
	}
	worker.Apply([]config.DeviceGroup{{Name: "新分组", DeviceIDs: []string{testutil.Device}}}, []string{testutil.Device}, cfg.Cookie, cfg.BackupCookies)
	await(testutil.NewSession)
	if s := m.Snapshot(t.Context()); s.Groups[0].Name != "新分组" || s.Summary.Known != 1 {
		t.Fatal("group update lost the latest valid reading")
	}
}
