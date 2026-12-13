package main

import (
	"database/sql"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"regexp"
	"time"

	"github.com/labstack/echo/v5"
)

var visitorPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var beijing = time.FixedZone("Asia/Shanghai", 8*3600)

func openStats() (*sql.DB, error) {
	path := os.Getenv("CHARGER_STATS_DB")
	if path == "" {
		path = "visits.sqlite"
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(sessionCheckSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS hourly(name TEXT NOT NULL,hour INTEGER NOT NULL,free INTEGER NOT NULL,total INTEGER NOT NULL,PRIMARY KEY(name,hour)) WITHOUT ROWID"); err != nil {
		db.Close()
		return nil, err
	}
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS daily_visits(day TEXT NOT NULL, visitor TEXT NOT NULL, PRIMARY KEY(day,visitor)) WITHOUT ROWID")
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (m *Monitor) recordActive(c *echo.Context) error {
	r := c.Request()
	id := r.Header.Get("X-Visitor-ID")
	if !visitorPattern.MatchString(id) {
		return c.String(400, "无效访客标识\n")
	}
	for _, g := range m.snapshot(r.Context()).Groups {
		if g.KnownDevices == 0 {
			continue
		}
		day := time.Now().In(beijing).Format(time.DateOnly)
		_, err := m.stats.ExecContext(r.Context(), "INSERT OR IGNORE INTO daily_visits(day,visitor) VALUES(?,?)", day, id)
		if err != nil {
			return c.String(503, "统计暂不可用\n")
		}
		return c.String(200, day)
	}
	return c.NoContent(204)
}

func printStats() error {
	db, err := openStats()
	if err != nil {
		return err
	}
	defer db.Close()
	today := time.Now().In(beijing)
	fmt.Println("北京时间       日活（独立浏览器）")
	for i := 6; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format(time.DateOnly)
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM daily_visits WHERE day=?", day).Scan(&count); err != nil {
			return err
		}
		fmt.Printf("%s     %d\n", day, count)
	}
	return nil
}
