package main

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func jobBudgetTestApp(t *testing.T, path string) *app {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	a := &app{db: db}
	if err := a.initJobBudget(); err != nil {
		t.Fatal(err)
	}
	return a
}

func jobBudgetTestReserve(a *app, owner int64, id string, amount, cap int) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := reserveJob(tx, owner, id, amount, cap); err != nil {
		return err
	}
	return tx.Commit()
}

func TestJobBudgetTransaction(t *testing.T) {
	a := jobBudgetTestApp(t, ":memory:")
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := reserveJob(tx, 1, "one", 60, 100); err != nil {
		t.Fatal(err)
	}
	if err := reserveJob(tx, 1, "two", 41, 100); !errors.Is(err, errJobBudgetLimit) {
		t.Fatalf("uncommitted reservation was ignored: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if used, err := a.jobUsed(1); err != nil || used != 0 {
		t.Fatalf("used after rollback = %d, %v", used, err)
	}
	for range 2 {
		if err := jobBudgetTestReserve(a, 1, "one", 100, 100); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.initJobBudget(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		owner       int64
		id          string
		amount, cap int
	}{
		{1, "one", 10, 100}, {2, "one", 100, 100}, {1, " ", 1, 100},
		{1, "bad", 0, 100}, {1, "bad", -1, 100}, {2, "bad", 1, 0},
		{1, "overflow", math.MaxInt, math.MaxInt},
	} {
		if err := jobBudgetTestReserve(a, tc.owner, tc.id, tc.amount, tc.cap); err == nil {
			t.Fatalf("unexpected acceptance: %+v", tc)
		}
	}
	if err := jobBudgetTestReserve(a, 2, "other", 20, 20); err != nil {
		t.Fatal(err)
	}
	for owner, want := range map[int64]int{1: 100, 2: 20} {
		if used, err := a.jobUsed(owner); err != nil || used != want {
			t.Fatalf("owner %d used = %d, %v", owner, used, err)
		}
	}
}

func TestJobBudgetUTC8(t *testing.T) {
	a := jobBudgetTestApp(t, ":memory:")
	midnight := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).Unix()
	if jobBudgetDay(midnight-1) != "2026-12-31" || jobBudgetDay(midnight) != "2027-01-01" {
		t.Fatal("unexpected UTC+8 boundary")
	}
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, step := range []struct {
		id   string
		at   int64
		want error
	}{
		{"previous", midnight - 1, nil},
		{"blocked", midnight - 1, errJobBudgetLimit},
		{"previous", midnight, nil},
		{"next", midnight, nil},
		{"blocked", midnight, errJobBudgetLimit},
	} {
		if err := reserveJobAt(tx, 1, step.id, 50, 50, step.at); !errors.Is(err, step.want) {
			t.Fatalf("%+v: %v", step, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM job_budget").Scan(&count); err != nil || count != 2 {
		t.Fatalf("charged jobs = %d, %v", count, err)
	}
}

func TestJobBudgetConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget.sqlite")
	apps := []*app{jobBudgetTestApp(t, path), jobBudgetTestApp(t, path)}
	const requests = 16
	start := make(chan struct{})
	results := make(chan error, requests)
	for i := range requests {
		go func() {
			<-start
			results <- jobBudgetTestReserve(apps[i%2], 1, fmt.Sprint(i), 25, 100)
		}()
	}
	close(start)
	var accepted int
	for range requests {
		err := <-results
		if err == nil {
			accepted++
		} else if !errors.Is(err, errJobBudgetLimit) {
			t.Errorf("reservation failed: %v", err)
		}
	}
	used, err := apps[0].jobUsed(1)
	if err != nil || accepted != 4 || used != 100 {
		t.Fatalf("accepted = %d, used = %d, err = %v", accepted, used, err)
	}
	t.Logf("local estimates: %d accepted, %d denied, %d fen used", accepted, requests-accepted, used)
}
