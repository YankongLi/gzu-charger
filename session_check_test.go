package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestScheduledSessionObservation(t *testing.T) {
	var calls atomic.Int32
	m, _ := mockMonitor(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("PHPSESSID")
		if err != nil {
			t.Error(err)
			return
		}
		switch calls.Add(1) {
		case 1: // No Set-Cookie
		case 2:
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: c.Value, Path: "/"})
		case 3:
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: newSession, Path: "/"})
		case 4:
			if c.Value != newSession {
				t.Error("new session was not used")
			}
			http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: oldSession, Path: "/unrelated"})
		case 5:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, goodBody())
	})
	t.Setenv("CHARGER_STATS_DB", ":memory:")
	db, err := openStats()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.stats = db
	for range 5 {
		m.collect(t.Context())
	}
	rows, err := readSessionChecks(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	c := rows[0]
	if c.Samples != 4 || c.Issued != 3 || c.Changed != 1 || c.LastChange == "—" || rows[1].Samples != 0 {
		t.Fatalf("unexpected observations %+v", rows)
	}
}
