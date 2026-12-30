// Package spot simulates one offline CPU workload. Only the local SQLite
// ledger changes. It has no cloud, command execution or credential interface.
package spot

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

var (
	ErrNotFound = errors.New("spot: request not found")
	ErrConflict = errors.New("spot: request ID already bound to a different plan")
	ErrApproval = errors.New("spot: matching approval required")
	ErrBusy     = errors.New("spot: simulation slot occupied")
	ErrFrozen   = errors.New("spot: purchases frozen pending cleanup")
)

// Ledger is safe to use concurrently, including through multiple handles.
type Ledger struct {
	db  *sql.DB
	now func() int64
}

// This tiny demo uses a single versioned snapshot per directory. A step
// commits its event, reservation and simulated provider changes together.
// The simulated fleet is independent of the scheduler's instance bindings.
type world struct {
	Version int
	Now     int64
	Jobs    map[string]*Job
	Fleet   []machine
	Offers  []offer
}

// Open requires a dedicated simulation directory. It never opens app data.
func Open(dir string) (*Ledger, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("spot: missing simulation directory")
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", filepath.Join(path, "spot-demo.sqlite"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initialize(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Ledger{db: db, now: func() int64 { return time.Now().Unix() }}, nil
}

// Create both table and row in a single transaction. Never silently replace
// a missing snapshot with an empty fleet in an existing ledger.
func initialize(db *sql.DB) error {
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='simulation')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		initial, err := json.Marshal(world{
			Version: 1, Jobs: map[string]*Job{}, Fleet: []machine{},
			Offers: []offer{{"sim-a", maxRate, true}, {"sim-b", maxRate, true}, {"sim-c", maxRate, true}},
		})
		if err != nil {
			return err
		}
		if _, err = tx.Exec("CREATE TABLE simulation(id INTEGER PRIMARY KEY CHECK(id=1), snapshot BLOB NOT NULL)"); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO simulation VALUES(1,?)", initial); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (l *Ledger) Close() error { return l.db.Close() }

// Get returns a detached snapshot. Reading a job cannot approve or advance it.
func (l *Ledger) Get(id string) (Job, error) { return l.transact(id, nil) }

func (l *Ledger) transact(id string, change func(*world) error) (Job, error) {
	// With this driver serializable writes acquire BEGIN IMMEDIATE before
	// reading. Concurrent schedulers cannot both claim the last slot.
	opts := &sql.TxOptions{Isolation: sql.LevelSerializable}
	if change == nil {
		opts = &sql.TxOptions{ReadOnly: true}
	}
	tx, err := l.db.BeginTx(context.Background(), opts)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	var raw []byte
	if err = tx.QueryRow("SELECT snapshot FROM simulation WHERE id=1").Scan(&raw); err != nil {
		return Job{}, err
	}
	var w world
	if err = json.Unmarshal(raw, &w); err != nil {
		return Job{}, err
	}
	if w.Version != 1 || w.Jobs == nil || w.Fleet == nil || len(w.Offers) != 3 {
		return Job{}, errors.New("spot: invalid or unsupported ledger")
	}
	for key, j := range w.Jobs {
		if j == nil || !j.Simulated || j.RequestID != key || len(j.Events) == 0 ||
			j.State != j.Events[len(j.Events)-1].State ||
			(len(j.Attempts) == 0 && j.State != planned && j.State != approved && j.State != blocked) {
			return Job{}, errors.New("spot: inconsistent job snapshot")
		}
	}
	if change != nil {
		w.Now = max(w.Now, l.now())
		if err = change(&w); err != nil {
			return Job{}, err
		}
		updated, err := json.Marshal(&w)
		if err != nil {
			return Job{}, err
		}
		if !bytes.Equal(updated, raw) {
			if _, err = tx.Exec("UPDATE simulation SET snapshot=? WHERE id=1", updated); err != nil {
				return Job{}, err
			}
		}
	}
	j := w.Jobs[id]
	if j == nil {
		return Job{}, ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return Job{}, err
	}
	return *j, nil
}

func (l *Ledger) changeJob(id string, change func(*world, *Job) error) (Job, error) {
	return l.transact(id, func(w *world) error {
		j := w.Jobs[id]
		if j == nil {
			return ErrNotFound
		}
		return change(w, j)
	})
}
