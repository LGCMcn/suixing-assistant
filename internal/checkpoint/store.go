package checkpoint

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

const schema = `
CREATE TABLE jobs (
    id INTEGER PRIMARY KEY,
    owner INTEGER NOT NULL,
    project TEXT NOT NULL,
    task TEXT NOT NULL,
    input_version TEXT NOT NULL,
    plan TEXT NOT NULL,
    UNIQUE(owner, project, task, input_version)
) STRICT;
CREATE TABLE attempts (
    job_id INTEGER NOT NULL REFERENCES jobs(id),
    step TEXT NOT NULL,
    attempt INTEGER NOT NULL CHECK (attempt > 0),
    progress INTEGER NOT NULL CHECK (progress BETWEEN 0 AND 100),
    receipt TEXT NOT NULL CHECK (receipt = '' OR progress = 100),
    updated INTEGER NOT NULL,
    PRIMARY KEY (job_id, step, attempt)
) STRICT;
PRAGMA user_version = 1;`

// Store owns an independent local SQLite database.
type Store struct {
	db *sql.DB
}

// Open requires an explicit absolute directory. Job identifiers never become paths.
func Open(dir string) (*Store, error) {
	if !filepath.IsAbs(dir) || strings.HasPrefix(filepath.ToSlash(dir), "//") {
		return nil, ErrInvalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := driver.Open(filepath.Join(dir, "checkpoints.sqlite"), func(c *sqlite3.Conn) error {
		return c.Exec("PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL;")
	})
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	err = s.write(context.Background(), func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		switch version {
		case 0:
			// Only initialize an empty file. An unrelated or unversioned
			// history must not silently acquire a new, empty jobs table.
			var populated bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema)").Scan(&populated); err != nil {
				return err
			}
			if populated {
				return ErrIncompatible
			}
			_, err := tx.Exec(schema)
			return err
		case 1:
			var tables int
			if err := tx.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('jobs','attempts')").Scan(&tables); err != nil {
				return err
			}
			if tables != 2 {
				return ErrIncompatible
			}
			return nil
		default:
			return ErrIncompatible
		}
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the local database.
func (s *Store) Close() error { return s.db.Close() }

// The driver uses BEGIN IMMEDIATE for serializable writes. Acquire the writer
// lock before reading, including when two Store instances open the same file.
func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Register freezes the ordered plan for this exact input. It never resets progress.
func (s *Store) Register(ctx context.Context, job Job, plan []Step) error {
	if !job.valid() || !validPlan(plan) {
		return ErrInvalid
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		_, saved, err := lookup(ctx, tx, job)
		if errors.Is(err, ErrNotFound) {
			_, err = tx.ExecContext(ctx, `INSERT INTO jobs(owner,project,task,input_version,plan)
                VALUES(?,?,?,?,?)`, job.Owner, job.Project, job.Task, job.InputVersion, string(raw))
			return err
		}
		if err != nil {
			return err
		}
		if !slices.Equal(saved, plan) {
			return ErrConflict
		}
		return nil
	})
}

func lookup(ctx context.Context, tx *sql.Tx, j Job) (int64, []Step, error) {
	var id int64
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT id,plan FROM jobs
        WHERE owner=? AND project=? AND task=? AND input_version=?`,
		j.Owner, j.Project, j.Task, j.InputVersion).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, ErrNotFound
	}
	if err != nil {
		return 0, nil, err
	}
	var plan []Step
	if json.Unmarshal([]byte(raw), &plan) != nil || !validPlan(plan) {
		return 0, nil, ErrIncompatible
	}
	return id, plan, nil
}

func load(ctx context.Context, tx *sql.Tx, job Job) (int64, []Status, error) {
	id, plan, err := lookup(ctx, tx, job)
	if err != nil {
		return 0, nil, err
	}
	states := make([]Status, len(plan))
	index := make(map[string]int, len(plan))
	for i, step := range plan {
		states[i].Step = step
		index[step.ID] = i
	}
	rows, err := tx.QueryContext(ctx, `SELECT step,attempt,progress,receipt,updated
        FROM attempts WHERE job_id=? ORDER BY step,attempt`, id)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var step string
		var a Attempt
		if err := rows.Scan(&step, &a.Number, &a.Progress, &a.Receipt, &a.Updated); err != nil {
			return 0, nil, err
		}
		i, ok := index[step]
		if !ok {
			return 0, nil, ErrIncompatible
		}
		states[i].Attempts = append(states[i].Attempts, a)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if err := decide(states); err != nil {
		return 0, nil, err
	}
	return id, states, nil
}

// Recover returns a consistent, read-only view. At most one step has Run or Review.
func (s *Store) Recover(ctx context.Context, job Job) ([]Status, error) {
	if !job.valid() {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, states, err := load(ctx, tx, job)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return states, nil
}

// change validates the claim against the latest committed plan and history.
// The caller must not dispatch anything when a commit fails or is ambiguous.
func (s *Store) change(ctx context.Context, job Job, step string, number int64, edit func(Status) (Attempt, error)) (bool, error) {
	if !job.valid() || !validID(step) || number <= 0 {
		return false, ErrInvalid
	}
	changed := false
	err := s.write(ctx, func(tx *sql.Tx) error {
		id, states, err := load(ctx, tx, job)
		if err != nil {
			return err
		}
		var previous int64
		for _, state := range states {
			last := state.Latest()
			if state.ID != step {
				previous = last.Number
				continue
			}
			if state.Action == Wait || number < previous || number < last.Number {
				return ErrConflict
			}
			next, err := edit(state)
			if err != nil || next == last {
				return err
			}
			changed = true
			_, err = tx.ExecContext(ctx, `INSERT INTO attempts(job_id,step,attempt,progress,receipt,updated)
                VALUES(?,?,?,?,?,?)
                ON CONFLICT(job_id,step,attempt) DO UPDATE SET
                progress=excluded.progress, receipt=excluded.receipt, updated=excluded.updated`,
				id, step, next.Number, next.Progress, next.Receipt, time.Now().Unix())
			return err
		}
		return ErrNotFound
	})
	return changed && err == nil, err
}
