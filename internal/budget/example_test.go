package budget_test

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	"personal.assistant/settings/internal/budget"
)

func ExampleLedger() {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		panic(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	l, err := budget.New(ctx, db)
	if err != nil {
		panic(err)
	}
	if err := l.SetLimits(ctx, 7, budget.Limits{DailyCents: 100, MonthlyCents: 300}); err != nil {
		panic(err)
	}

	key := budget.Key{UserID: 7, ProjectID: "demo", TaskID: "task", AttemptID: "1"}
	for i, e := range []budget.Event{
		{Key: key, ID: "hold", Kind: budget.Reserve, Cents: 80},
		{Key: key, ID: "usage", Kind: budget.Estimate, Cents: 45},
		{Key: key, ID: "bill", Kind: budget.Settle, Cents: 39},
	} {
		at := int64(1800000000 + i)
		entry, err := l.Apply(ctx, at, e)
		if err != nil {
			panic(err)
		}
		b, err := l.Balance(ctx, key.UserID, at)
		if err != nil {
			panic(err)
		}
		fmt.Printf("模拟 %s 变动 %+d 分，日剩余 %d 分\n", e.Kind, entry.DeltaCents, b.Day.RemainingCents())
	}
	// Output:
	// 模拟 reserve 变动 +80 分，日剩余 20 分
	// 模拟 estimate 变动 -35 分，日剩余 55 分
	// 模拟 settle 变动 -6 分，日剩余 61 分
}
