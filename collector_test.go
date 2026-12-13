package main

import (
	"net/http"
	"testing"
	"time"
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
		http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: newSession, Path: "/"})
		w.Write([]byte(goodBody()))
	})
	cfg := Config{Cookie: "PHPSESSID=" + oldSession}
	worker := newCollector(t.Context(), m, cfg)
	defer worker.stop()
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
	await(oldSession)
	deadline := time.Now().Add(2 * time.Second)
	for m.snapshot(t.Context()).Summary.Known == 0 {
		if time.Now().After(deadline) {
			t.Fatal("first batch not published")
		}
		time.Sleep(time.Millisecond)
	}
	worker.apply([]DeviceGroup{{"新分组", []string{testDevice}}}, []string{testDevice}, cfg.Cookie, cfg.BackupCookies)
	await(newSession)
	if s := m.snapshot(t.Context()); s.Groups[0].Name != "新分组" || s.Summary.Known != 1 {
		t.Fatal("group update lost the latest valid reading")
	}
}
