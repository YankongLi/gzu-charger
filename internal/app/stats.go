package app

import (
	"context"
	"fmt"
	"time"

	"gzu-charge-monitor/internal/store"
)

func printStats() error {
	db, err := store.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	today := time.Now().In(store.Beijing)
	fmt.Println("北京时间       日活（独立浏览器）")
	for i := 6; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format(time.DateOnly)
		count, err := store.VisitCount(context.Background(), db, day)
		if err != nil {
			return err
		}
		fmt.Printf("%s     %d\n", day, count)
	}
	return nil
}
