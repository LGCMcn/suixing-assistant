// Package budget records simulated costs in integer cents in a caller-owned
// SQLite database. All times are caller-supplied Unix seconds.
package budget

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrInvalid      = errors.New("budget: invalid input")
	ErrNoLimits     = errors.New("budget: limits not configured")
	ErrInsufficient = errors.New("budget: insufficient allowance")
	ErrConflict     = errors.New("budget: event ID reused with different content")
	ErrTransition   = errors.New("budget: invalid attempt transition")
	ErrClock        = errors.New("budget: time moved backwards")
	ErrOverflow     = errors.New("budget: period total exceeds int64")
)

type Limits struct {
	DailyCents, MonthlyCents int64
}

// Key identifies a single attempt. Retries of a task use distinct attempt IDs.
type Key struct {
	UserID                       int64
	ProjectID, TaskID, AttemptID string
}

type Kind string

const (
	Reserve  Kind = "reserve"
	Estimate Kind = "estimate"
	Settle   Kind = "settle"
	Correct  Kind = "correct"
	Release  Kind = "release"
)

// Event.ID is unique per user. Cents is the new total, never an increment.
type Event struct {
	Key   Key
	ID    string
	Kind  Kind
	Cents int64
}

// Entry records the original decision. DeniedBy is "day" or "month" when
// reservation failed. Replayed is set only on a duplicate Apply response.
type Entry struct {
	Event
	At, BookedAt int64
	DeltaCents   int64
	DeniedBy     string
	Replayed     bool
	Simulated    bool
}

type Period struct {
	LimitCents, ReservedCents, EstimatedCents, SettledCents int64
}

// RemainingCents can be negative after an overrun or a limit reduction.
func (p Period) RemainingCents() int64 {
	return p.LimitCents - p.ReservedCents - p.EstimatedCents - p.SettledCents
}

type Balance struct {
	Day, Month Period
	Simulated  bool
}

type Ledger struct {
	db *sql.DB
}

func validID(id string) bool {
	return strings.TrimSpace(id) != "" && utf8.ValidString(id) && !strings.ContainsRune(id, 0)
}

func (k Key) valid() bool {
	return k.UserID > 0 && validID(k.ProjectID) && validID(k.TaskID) && validID(k.AttemptID)
}

func (e Event) valid() bool {
	if !e.Key.valid() || !validID(e.ID) || e.Cents < 0 {
		return false
	}
	switch e.Kind {
	case Reserve:
		return e.Cents > 0
	case Estimate, Settle, Correct:
		return true
	case Release:
		return e.Cents == 0
	default:
		return false
	}
}

// Restrict to nonnegative Unix seconds through year 9999.
func validTime(at int64) bool { return at >= 0 && at <= 253402300799 }

func transition(prev, next Kind) bool {
	switch next {
	case Reserve:
		return prev == ""
	case Estimate, Release:
		return prev == Reserve
	case Settle:
		return prev == Reserve || prev == Estimate
	case Correct:
		return prev == Settle || prev == Correct
	}
	return false
}

// Apply atomically admits a reservation or replaces the attempt's previous
// amount. A denied reservation is also durable. Retry with the same ID on
// uncertain commit and check Replayed before starting any new work.
func (l *Ledger) Apply(ctx context.Context, at int64, e Event) (Entry, error) {
	if !validTime(at) || !e.valid() {
		return Entry{}, ErrInvalid
	}
	// The project's SQLite driver maps serializable to BEGIN IMMEDIATE.
	// Acquire the write lock before reading either the replay key or balance.
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback()

	prior, err := findEvent(ctx, tx, e.Key.UserID, e.ID)
	if err == nil {
		if prior.Event != e {
			return Entry{}, ErrConflict
		}
		prior.Replayed = true
		return prior, prior.decision()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Entry{}, err
	}

	limits, last, err := readLimits(ctx, tx, e.Key.UserID)
	if err != nil {
		return Entry{}, err
	}
	prev, err := current(ctx, tx, e.Key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Entry{}, err
	}
	// A stale request cannot open a new hold in a previous period. Closing
	// an older attempt need not wait for unrelated attempts on the account.
	if (e.Kind == Reserve && at < last) || at < prev.At {
		return Entry{}, ErrClock
	}
	if !transition(prev.Kind, e.Kind) {
		return Entry{}, ErrTransition
	}
	next := Entry{Event: e, At: at, BookedAt: at, DeltaCents: e.Cents - prev.Cents, Simulated: true}
	if prev.Kind == Estimate || prev.Kind == Settle || prev.Kind == Correct {
		// A late bill revises the original charge, not today's spending.
		next.BookedAt = prev.BookedAt
	}
	if e.Kind == Reserve {
		b, err := readBalance(ctx, tx, e.Key.UserID, at, limits)
		if err != nil {
			return Entry{}, err
		}
		switch {
		case e.Cents > b.Day.RemainingCents():
			next.DeniedBy = "day"
		case e.Cents > b.Month.RemainingCents():
			next.DeniedBy = "month"
		}
		if next.DeniedBy != "" {
			next.DeltaCents = 0
		}
	}
	if err := record(ctx, tx, prev, next); err != nil {
		return Entry{}, err
	}
	// Incurred costs must be recorded even if they exceed the limits. Only
	// an unrepresentable total requires rolling the replacement back.
	if e.Kind != Reserve && next.DeltaCents > 0 {
		if _, err := readBalance(ctx, tx, e.Key.UserID, next.BookedAt, limits); err != nil {
			return Entry{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	return next, next.decision()
}

func (e Entry) decision() error {
	if e.DeniedBy != "" {
		return ErrInsufficient
	}
	return nil
}

// Balance returns current entries attributed to the UTC day and month
// containing at, including outstanding reservations from earlier periods.
func (l *Ledger) Balance(ctx context.Context, userID, at int64) (Balance, error) {
	if userID <= 0 || !validTime(at) {
		return Balance{}, ErrInvalid
	}
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Balance{}, err
	}
	defer tx.Rollback()
	limits, _, err := readLimits(ctx, tx, userID)
	if err != nil {
		return Balance{}, err
	}
	return readBalance(ctx, tx, userID, at, limits)
}

func (p *Period) add(kind Kind, cents int64) error {
	if cents > math.MaxInt64-p.ReservedCents-p.EstimatedCents-p.SettledCents {
		return ErrOverflow
	}
	switch kind {
	case Reserve:
		p.ReservedCents += cents
	case Estimate:
		p.EstimatedCents += cents
	case Settle, Correct:
		p.SettledCents += cents
	}
	return nil
}

func readBalance(ctx context.Context, tx *sql.Tx, userID, at int64, limits Limits) (Balance, error) {
	t := time.Unix(at, 0).UTC()
	day := t.Truncate(24 * time.Hour).Unix()
	month := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err := tx.QueryContext(ctx, `SELECT kind, cents, booked_at FROM budget_events
		WHERE user_id=? AND is_current=1 AND kind<>'release'
		AND booked_at<? AND (kind='reserve' OR booked_at>=?)`,
		userID, month.AddDate(0, 1, 0).Unix(), month.Unix())
	if err != nil {
		return Balance{}, err
	}
	defer rows.Close()
	b := Balance{
		Day:       Period{LimitCents: limits.DailyCents},
		Month:     Period{LimitCents: limits.MonthlyCents},
		Simulated: true,
	}
	for rows.Next() {
		var kind Kind
		var cents, booked int64
		if err := rows.Scan(&kind, &cents, &booked); err != nil {
			return Balance{}, err
		}
		if err := b.Month.add(kind, cents); err != nil {
			return Balance{}, err
		}
		if booked < day+86400 && (kind == Reserve || booked >= day) {
			if err := b.Day.add(kind, cents); err != nil {
				return Balance{}, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return Balance{}, err
	}
	return b, nil
}
