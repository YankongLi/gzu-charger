package store

import (
	"context"
	"database/sql"
	"time"
)

type TrafficReport struct {
	FirstHour                                           string
	TotalRequests, TotalViews, TotalStatus, TotalErrors int64

	DAU, Views, Requests, Status int64

	Routes map[string]TrafficCounts
	Order  []string
	Hours  map[int64]int64
}

func ReadTraffic(ctx context.Context, db *sql.DB, now time.Time) (TrafficReport, error) {
	var data TrafficReport
	year, month, day := now.Date()
	midnight := time.Date(year, month, day, 0, 0, 0, 0, Beijing).Unix() / 3600
	hour := now.Unix() / 3600

	var first sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MIN(first_hour), COALESCE(SUM(requests),0), COALESCE(SUM(views),0), COALESCE(SUM(status),0), COALESCE(SUM(errors),0)
 FROM (SELECT first_hour, requests, views, status, errors FROM traffic_archive
 UNION ALL SELECT MIN(hour), SUM(requests), SUM(views), SUM(CASE WHEN path='/api/status' THEN requests ELSE 0 END), SUM(errors) FROM traffic_hour)`).Scan(&first, &data.TotalRequests, &data.TotalViews, &data.TotalStatus, &data.TotalErrors); err != nil {
		return data, err
	}
	if first.Valid {
		data.FirstHour = time.Unix(first.Int64*3600, 0).In(Beijing).Format("2006-01-02 15:00")
	}
	dau, err := VisitCount(ctx, db, now.Format(time.DateOnly))
	if err != nil {
		return data, err
	}
	data.DAU = dau
	rows, err := db.QueryContext(ctx, `SELECT hour,path,requests,errors,bytes,micros,views FROM traffic_hour WHERE hour BETWEEN ? AND ? ORDER BY path,hour`, hour-23, hour)
	if err != nil {
		return data, err
	}
	defer rows.Close()
	hours := make(map[int64]int64)
	routes := make(map[string]TrafficCounts)
	var order []string
	for rows.Next() {
		var h int64
		var path string
		var n TrafficCounts
		if err := rows.Scan(&h, &path, &n.Requests, &n.Errors, &n.Bytes, &n.Micros, &n.Views); err != nil {
			return data, err
		}
		hours[h] += n.Requests
		if h < midnight {
			continue
		}
		if _, ok := routes[path]; !ok {
			order = append(order, path)
		}
		a := routes[path]
		a.add(n)
		routes[path] = a
		data.Requests += n.Requests
		data.Views += n.Views
		if path == "/api/status" {
			data.Status += n.Requests
		}
	}
	if err := rows.Err(); err != nil {
		return data, err
	}

	data.Hours, data.Routes, data.Order = hours, routes, order
	return data, nil
}
