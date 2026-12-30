package budget

import (
	"context"
	"database/sql"
	"errors"
)

const schema = `
CREATE TABLE IF NOT EXISTS budget_limits (
	user_id INTEGER PRIMARY KEY CHECK(user_id>0),
	daily INTEGER NOT NULL CHECK(daily>=0),
	monthly INTEGER NOT NULL CHECK(monthly>=0),
	last_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE IF NOT EXISTS budget_events (
	seq INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES budget_limits(user_id),
	project_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	attempt_id TEXT NOT NULL,
	event_id TEXT NOT NULL,
	kind TEXT NOT NULL CHECK(kind IN ('reserve','estimate','settle','correct','release')),
	cents INTEGER NOT NULL CHECK(cents>=0),
	at INTEGER NOT NULL,
	booked_at INTEGER NOT NULL,
	delta INTEGER NOT NULL,
	denied_by TEXT NOT NULL CHECK(denied_by IN ('','day','month')),
	is_current INTEGER NOT NULL CHECK(is_current IN (0,1)),
	UNIQUE(user_id,event_id),
	CHECK(denied_by='' OR (kind='reserve' AND is_current=0 AND delta=0))
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS budget_current
	ON budget_events(user_id,project_id,task_id,attempt_id) WHERE is_current=1;
CREATE INDEX IF NOT EXISTS budget_history
	ON budget_events(user_id,project_id,task_id,attempt_id,seq);
`

// New creates missing tables and reuses persisted limits, events and holds.
// The caller owns db and its connection settings.
func New(ctx context.Context, db *sql.DB) (*Ledger, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, err
	}
	return &Ledger{db: db}, nil
}

// SetLimits replaces both user caps without resetting usage. Zero blocks
// new reservations. Missing limits never grant an implicit allowance.
func (l *Ledger) SetLimits(ctx context.Context, userID int64, limits Limits) error {
	if userID <= 0 || limits.DailyCents < 0 || limits.MonthlyCents < 0 {
		return ErrInvalid
	}
	_, err := l.db.ExecContext(ctx, `INSERT INTO budget_limits(user_id,daily,monthly) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET daily=excluded.daily, monthly=excluded.monthly`,
		userID, limits.DailyCents, limits.MonthlyCents)
	return err
}

func readLimits(ctx context.Context, tx *sql.Tx, userID int64) (Limits, int64, error) {
	var limits Limits
	var last int64
	err := tx.QueryRowContext(ctx, `SELECT daily,monthly,last_at FROM budget_limits WHERE user_id=?`,
		userID).Scan(&limits.DailyCents, &limits.MonthlyCents, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return Limits{}, 0, ErrNoLimits
	}
	return limits, last, err
}

const columns = `user_id,project_id,task_id,attempt_id,event_id,kind,cents,at,booked_at,delta,denied_by`

func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	e := Entry{Simulated: true}
	err := row.Scan(&e.Key.UserID, &e.Key.ProjectID, &e.Key.TaskID, &e.Key.AttemptID,
		&e.ID, &e.Kind, &e.Cents, &e.At, &e.BookedAt, &e.DeltaCents, &e.DeniedBy)
	return e, err
}

func findEvent(ctx context.Context, tx *sql.Tx, userID int64, id string) (Entry, error) {
	return scanEntry(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM budget_events
		WHERE user_id=? AND event_id=?`, userID, id))
}

func current(ctx context.Context, tx *sql.Tx, k Key) (Entry, error) {
	return scanEntry(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM budget_events
		WHERE user_id=? AND project_id=? AND task_id=? AND attempt_id=? AND is_current=1`,
		k.UserID, k.ProjectID, k.TaskID, k.AttemptID))
}

func record(ctx context.Context, tx *sql.Tx, prev, next Entry) error {
	k := next.Key
	if prev.Kind != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE budget_events SET is_current=0
			WHERE user_id=? AND event_id=?`, k.UserID, prev.ID); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO budget_events(`+columns+`,is_current)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, k.UserID, k.ProjectID, k.TaskID, k.AttemptID,
		next.ID, next.Kind, next.Cents, next.At, next.BookedAt, next.DeltaCents,
		next.DeniedBy, next.DeniedBy == "")
	if err != nil || next.DeniedBy != "" {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE budget_limits SET last_at=max(last_at,?) WHERE user_id=?`, next.At, k.UserID)
	return err
}

// History returns all committed decisions for exactly one attempt in commit
// order, including denials. An unknown key returns an empty slice.
func (l *Ledger) History(ctx context.Context, k Key) ([]Entry, error) {
	if !k.valid() {
		return nil, ErrInvalid
	}
	return l.entries(ctx, `WHERE user_id=? AND project_id=? AND task_id=? AND attempt_id=?`,
		k.UserID, k.ProjectID, k.TaskID, k.AttemptID)
}

// Pending lists active holds and unbilled estimates to reconcile after restart.
func (l *Ledger) Pending(ctx context.Context, userID int64) ([]Entry, error) {
	if userID <= 0 {
		return nil, ErrInvalid
	}
	return l.entries(ctx, `WHERE user_id=? AND is_current=1 AND kind IN ('reserve','estimate')`, userID)
}

func (l *Ledger) entries(ctx context.Context, where string, args ...any) ([]Entry, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT `+columns+` FROM budget_events `+where+` ORDER BY seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
