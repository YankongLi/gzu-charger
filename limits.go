package main

import (
	"net"
	"sync"
	"time"
)

type minuteLimits struct {
	mu    sync.Mutex
	until time.Time
	peers map[string]int
}

func (l *minuteLimits) allow(remote string, now time.Time) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	if net.ParseIP(host).IsLoopback() {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.until) {
		l.until = now.Add(time.Minute)
		l.peers = make(map[string]int)
	}
	if l.peers[host] >= 180 || (l.peers[host] == 0 && len(l.peers) >= 16384) {
		return false
	}
	l.peers[host]++
	return true
}
