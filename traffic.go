package main

import (
	"database/sql"

	"log"

	"sync"
	"time"

	"github.com/labstack/echo/v5"
)

type bucketKey struct {
	hour int64
	path string
}
type trafficCounts struct{ Requests, Errors, Bytes, Micros, Views int64 }

func (a *trafficCounts) add(b trafficCounts) {
	a.Requests += b.Requests
	a.Errors += b.Errors
	a.Bytes += b.Bytes
	a.Micros += b.Micros
	a.Views += b.Views
}

type trafficMeter struct {
	mu      sync.Mutex
	pending map[bucketKey]trafficCounts
	db      *sql.DB
}

func (t *trafficMeter) measure(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		start := time.Now()
		err := next(c)
		response, status := echo.ResolveResponseStatus(c.Response(), err)
		path := c.Request().URL.Path
		switch path {
		case "/", "/healthz", "/api/status", "/api/active", "/api/history", "/api/places", "/api/query":
		default:
			path = "其他路径"
		}
		n := trafficCounts{Requests: 1, Micros: time.Since(start).Microseconds()}
		if response != nil {
			n.Bytes = response.Size
		}
		if status >= 400 {
			n.Errors = 1
		}
		if path == "/" && status == 200 && c.Request().Method == "GET" {
			n.Views = 1
		}
		key := bucketKey{start.Unix() / 3600, path}
		t.mu.Lock()
		a := t.pending[key]
		a.add(n)
		t.pending[key] = a
		t.mu.Unlock()
		return err
	}
}
func (t *trafficMeter) flush() error {
	t.mu.Lock()
	batch := t.pending
	t.pending = make(map[bucketKey]trafficCounts)
	t.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	err := t.writeBatch(batch)
	if err != nil {
		t.mu.Lock()
		for k, n := range batch {
			a := t.pending[k]
			a.add(n)
			t.pending[k] = a
		}
		t.mu.Unlock()
	}
	return err
}
func (t *trafficMeter) writeBatch(batch map[bucketKey]trafficCounts) error {
	tx, err := t.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, n := range batch {
		_, err = tx.Exec(`INSERT INTO traffic_hour VALUES(?,?,?,?,?,?,?) ON CONFLICT(hour,path) DO UPDATE SET
 requests=requests+excluded.requests, errors=errors+excluded.errors, bytes=bytes+excluded.bytes,
 micros=micros+excluded.micros, views=views+excluded.views`, k.hour, k.path, n.Requests, n.Errors, n.Bytes, n.Micros, n.Views)
		if err != nil {
			return err
		}
	}
	cutoff := time.Now().Unix()/3600 - 24*30
	if _, err = tx.Exec(`INSERT INTO traffic_archive(id, first_hour, requests, views, status, errors)
 SELECT 1, MIN(hour), SUM(requests), SUM(views), SUM(CASE WHEN path='/api/status' THEN requests ELSE 0 END), SUM(errors)
 FROM traffic_hour WHERE hour<=? HAVING COUNT(*)>0
 ON CONFLICT(id) DO UPDATE SET first_hour=min(first_hour,excluded.first_hour),
 requests=requests+excluded.requests, views=views+excluded.views,
 status=status+excluded.status, errors=errors+excluded.errors`, cutoff); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM traffic_hour WHERE hour<=?", cutoff); err != nil {
		return err
	}
	return tx.Commit()
}

func startTraffic(db *sql.DB) (*trafficMeter, func(), error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS traffic_hour(hour INTEGER,path TEXT,requests INTEGER, errors INTEGER, bytes INTEGER,micros INTEGER,views INTEGER,PRIMARY KEY(hour,path)) WITHOUT ROWID`)
	if err != nil {
		return nil, nil, err
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS traffic_archive(id INTEGER PRIMARY KEY, first_hour INTEGER NOT NULL, requests INTEGER NOT NULL, views INTEGER NOT NULL, status INTEGER NOT NULL, errors INTEGER NOT NULL)`)
	if err != nil {
		return nil, nil, err
	}
	t := &trafficMeter{db: db, pending: make(map[bucketKey]trafficCounts)}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
				if err := t.flush(); err != nil {
					log.Printf("写入流量统计：%v", err)
				}
			}
		}
	}()
	return t, func() {
		close(stop)
		<-done
		if err := t.flush(); err != nil {
			log.Printf("流量收尾写入失败：%v", err)
		}
	}, nil
}
