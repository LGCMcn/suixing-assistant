package main

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

var errJobBudgetLimit = errors.New("当日任务预算不足")

// The local estimate is charged once per job. Cancellation and cleanup do
// not refund it, and a replay after midnight keeps the original allocation.
func (a *app) initJobBudget() error {
	_, err := a.db.Exec(`
CREATE TABLE IF NOT EXISTS job_budget (
	job_id TEXT PRIMARY KEY,
	owner INTEGER NOT NULL CHECK(owner > 0),
	budget_day TEXT NOT NULL,
	reserve_fen INTEGER NOT NULL CHECK(reserve_fen > 0)
) STRICT;
CREATE INDEX IF NOT EXISTS job_budget_owner_day ON job_budget(owner, budget_day);`)
	return err
}

func jobBudgetDay(at int64) string {
	return time.Unix(at, 0).UTC().Add(8 * time.Hour).Format(time.DateOnly)
}

// reserveJob runs in the same transaction as the caller's job insertion.
func reserveJob(tx *sql.Tx, owner int64, jobID string, reserveFen, dailyFen int) error {
	return reserveJobAt(tx, owner, jobID, reserveFen, dailyFen, now())
}

func reserveJobAt(tx *sql.Tx, owner int64, jobID string, reserveFen, dailyFen int, at int64) error {
	if tx == nil || owner <= 0 || strings.TrimSpace(jobID) == "" || reserveFen <= 0 || dailyFen < 0 {
		return errors.New("任务预算参数无效")
	}

	// SQLite takes the writer lock before evaluating this INSERT's SELECT.
	// Compare with the remaining cap to avoid overflow in used + reserve.
	res, err := tx.Exec(`INSERT INTO job_budget(job_id, owner, budget_day, reserve_fen)
		SELECT ?1, ?2, ?3, ?4
		WHERE (SELECT COALESCE(SUM(reserve_fen), 0) FROM job_budget
		       WHERE owner = ?2 AND budget_day = ?3) <= ?5
		ON CONFLICT(job_id) DO NOTHING`,
		jobID, owner, jobBudgetDay(at), reserveFen, dailyFen-reserveFen)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return err
	}

	// An exact retry succeeds even when the original job exhausted the cap.
	var savedOwner int64
	var savedFen int
	err = tx.QueryRow("SELECT owner, reserve_fen FROM job_budget WHERE job_id = ?", jobID).
		Scan(&savedOwner, &savedFen)
	if errors.Is(err, sql.ErrNoRows) {
		return errJobBudgetLimit
	}
	if err != nil {
		return err
	}
	if savedOwner != owner || savedFen != reserveFen {
		return errors.New("任务预算记录不匹配")
	}
	return nil
}

// jobUsed returns the owner's estimated total for today in UTC+8, in fen.
func (a *app) jobUsed(owner int64) (int, error) {
	if owner <= 0 {
		return 0, errors.New("任务预算用户无效")
	}
	var used int
	err := a.db.QueryRow(`SELECT COALESCE(SUM(reserve_fen), 0) FROM job_budget
		WHERE owner = ? AND budget_day = ?`, owner, jobBudgetDay(now())).Scan(&used)
	return used, err
}
