package budget_test

import (
	"database/sql"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"personal.assistant/settings/internal/budget"
)

const day = 24 * 60 * 60

func openTest(t *testing.T, path string) (*sql.DB, *budget.Ledger) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	l, err := budget.New(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return db, l
}

func setCaps(t *testing.T, l *budget.Ledger, user, daily, monthly int64) {
	t.Helper()
	if err := l.SetLimits(t.Context(), user, budget.Limits{DailyCents: daily, MonthlyCents: monthly}); err != nil {
		t.Fatal(err)
	}
}

func attempt(id string) budget.Key {
	return budget.Key{UserID: 1, ProjectID: "sample", TaskID: "test-task", AttemptID: id}
}

func event(k budget.Key, id string, kind budget.Kind, cents int64) budget.Event {
	return budget.Event{Key: k, ID: id, Kind: kind, Cents: cents}
}

func apply(t *testing.T, l *budget.Ledger, at int64, e budget.Event, want error) budget.Entry {
	t.Helper()
	got, err := l.Apply(t.Context(), at, e)
	if !errors.Is(err, want) {
		t.Fatalf("Apply(%+v) error = %v, want %v", e, err, want)
	}
	if (want == nil || want == budget.ErrInsufficient) && (got.Event != e || !got.Simulated) {
		t.Fatalf("Apply(%+v) returned %+v", e, got)
	}
	return got
}

func balance(t *testing.T, l *budget.Ledger, user, at int64) budget.Balance {
	t.Helper()
	b, err := l.Balance(t.Context(), user, at)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Simulated {
		t.Fatal("expected explicit simulation flag")
	}
	return b
}

func TestReplacementAndCorrection(t *testing.T) {
	_, l := openTest(t, ":memory:")
	setCaps(t, l, 1, 100, 200)
	k := attempt("1")
	var history []budget.Entry
	for i, step := range []struct {
		id                      string
		kind                    budget.Kind
		cents, delta, remaining int64
	}{
		{"hold", budget.Reserve, 90, 90, 10},
		{"used", budget.Estimate, 55, -35, 45},
		{"billed", budget.Settle, 64, 9, 36},
		{"extra", budget.Correct, 105, 41, -5},
		{"refund", budget.Correct, 50, -55, 50},
	} {
		at := int64(i)
		entry := apply(t, l, at, event(k, step.id, step.kind, step.cents), nil)
		history = append(history, entry)
		if entry.Replayed || entry.DeltaCents != step.delta || entry.BookedAt != min(at, 1) {
			t.Fatalf("wrong replacement: %+v", entry)
		}
		b := balance(t, l, 1, at)
		if b.Day.RemainingCents() != step.remaining || b.Month.RemainingCents() != step.remaining+100 {
			t.Fatalf("after %s: %+v", step.kind, b)
		}
		if step.remaining < 0 {
			apply(t, l, at, event(attempt("2"), "blocked", budget.Reserve, 1), budget.ErrInsufficient)
		}
	}
	got, err := l.History(t.Context(), k)
	if err != nil || !slices.Equal(got, history) {
		t.Fatalf("history = %+v, %v", got, err)
	}
	other := attempt("2")
	apply(t, l, 5, event(other, "full", budget.Reserve, 50), nil)
	released := apply(t, l, 6, event(other, "cancel", budget.Release, 0), nil)
	if released.DeltaCents != -50 || balance(t, l, 1, 6).Day != (budget.Period{LimitCents: 100, SettledCents: 50}) {
		t.Fatalf("release did not free exactly the unused reservation: %+v", released)
	}
}

func TestDailyAndMonthlyCaps(t *testing.T) {
	_, l := openTest(t, ":memory:")
	setCaps(t, l, 1, 60, 100)
	k := attempt("1")
	apply(t, l, 0, event(k, "a", budget.Reserve, 60), nil)
	apply(t, l, 1, event(k, "b", budget.Settle, 55), nil)
	k = attempt("2")
	rejected := apply(t, l, day-1, event(k, "c", budget.Reserve, 6), budget.ErrInsufficient)
	if rejected.DeniedBy != "day" || rejected.DeltaCents != 0 {
		t.Fatal(rejected)
	}
	rejected = apply(t, l, day, event(k, "d", budget.Reserve, 46), budget.ErrInsufficient)
	if rejected.DeniedBy != "month" || rejected.DeltaCents != 0 {
		t.Fatal(rejected)
	}
	apply(t, l, day, event(k, "e", budget.Reserve, 45), nil)
	apply(t, l, day, event(k, "f", budget.Estimate, 40), nil)
	apply(t, l, day, event(attempt("3"), "g", budget.Reserve, 5), nil)
	b := balance(t, l, 1, day)
	if b.Day.RemainingCents() != 15 || b.Month != (budget.Period{
		LimitCents: 100, ReservedCents: 5, EstimatedCents: 40, SettledCents: 55,
	}) {
		t.Fatalf("wrong mixed period: %+v", b)
	}
	apply(t, l, day, event(attempt("4"), "h", budget.Reserve, 1), budget.ErrInsufficient)
}

func TestCarryAcrossMidnightAndLateBill(t *testing.T) {
	_, l := openTest(t, ":memory:")
	setCaps(t, l, 1, 100, 150)
	jan := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC).Unix()
	feb := jan + 31*day
	k := attempt("1")
	apply(t, l, jan-1, event(k, "hold", budget.Reserve, 80), nil)
	for _, at := range []int64{jan, jan + day} {
		b := balance(t, l, 1, at)
		if b.Day.ReservedCents != 80 || b.Month.ReservedCents != 80 {
			t.Fatalf("lost carry at %d: %+v", at, b)
		}
	}
	apply(t, l, jan+day, event(attempt("2"), "denied", budget.Reserve, 21), budget.ErrInsufficient)
	apply(t, l, jan+day, event(k, "ended", budget.Estimate, 60), nil)
	apply(t, l, feb, event(k, "bill", budget.Settle, 53), nil)
	entry := apply(t, l, feb+day, event(k, "revision", budget.Correct, 54), nil)
	if entry.BookedAt != jan+day || entry.At != feb+day || entry.DeltaCents != 1 {
		t.Fatal(entry)
	}
	want := budget.Period{LimitCents: 100, SettledCents: 54}
	if b := balance(t, l, 1, jan+day); b.Day != want || b.Month.SettledCents != 54 {
		t.Fatalf("original cost period = %+v", b)
	}
	for _, at := range []int64{jan - 1, feb, feb + day} {
		if b := balance(t, l, 1, at); b.Day.RemainingCents() != 100 || b.Month.RemainingCents() != 150 {
			t.Fatalf("double charge at %d: %+v", at, b)
		}
	}
}

func TestIsolatedKeys(t *testing.T) {
	_, l := openTest(t, ":memory:")
	setCaps(t, l, 1, 40, 100)
	setCaps(t, l, 2, 20, 60)
	base := attempt("1")
	project, task, other := base, base, base
	project.ProjectID = "other"
	task.TaskID = "other"
	other.UserID = 2
	for id, k := range map[string]budget.Key{"a": base, "b": project, "c": task, "d": attempt("2")} {
		apply(t, l, 1, event(k, id, budget.Reserve, 10), nil)
	}
	apply(t, l, 1, event(other, "a", budget.Reserve, 20), nil)
	apply(t, l, 2, event(task, "release", budget.Release, 0), nil)
	if balance(t, l, 1, 2).Day.ReservedCents != 30 || balance(t, l, 2, 2).Day.ReservedCents != 20 {
		t.Fatal("wrong account or attempt released")
	}
	h, err := l.History(t.Context(), other)
	if err != nil || len(h) != 1 || h[0].Key != other || h[0].Cents != 20 {
		t.Fatalf("other user's history = %+v, %v", h, err)
	}
	project.UserID = 2
	if h, err := l.History(t.Context(), project); err != nil || len(h) != 0 {
		t.Fatalf("unowned history = %+v, %v", h, err)
	}
	p, err := l.Pending(t.Context(), 1)
	if err != nil || len(p) != 3 {
		t.Fatalf("pending = %+v, %v", p, err)
	}
	for _, e := range p {
		if e.Key.UserID != 1 || e.Key == task {
			t.Fatalf("unexpected pending entry: %+v", e)
		}
	}
}

func TestInvalidAndOutOfOrder(t *testing.T) {
	ctx := t.Context()
	_, l := openTest(t, ":memory:")
	k := attempt("1")
	hold := event(k, "hold", budget.Reserve, 9)
	apply(t, l, 0, hold, budget.ErrNoLimits)
	if err := l.SetLimits(ctx, 1, budget.Limits{DailyCents: -1}); !errors.Is(err, budget.ErrInvalid) {
		t.Fatal(err)
	}
	setCaps(t, l, 1, 0, 100)
	apply(t, l, 0, event(k, "zero-cap", budget.Reserve, 1), budget.ErrInsufficient)
	setCaps(t, l, 1, 10, 100)
	for _, e := range []budget.Event{
		event(attempt(" "), "id", budget.Reserve, 1),
		event(k, "", budget.Reserve, 1),
		event(k, "id", "unknown", 1),
		event(k, "id", budget.Reserve, 0),
		event(k, "id", budget.Estimate, -1),
		event(k, "id", budget.Release, 1),
	} {
		apply(t, l, 0, e, budget.ErrInvalid)
	}
	apply(t, l, -1, hold, budget.ErrInvalid)
	apply(t, l, 1800000000000, hold, budget.ErrInvalid)
	apply(t, l, 0, event(k, "bill", budget.Settle, 2), budget.ErrTransition)
	apply(t, l, 2, hold, nil)
	apply(t, l, 1, event(attempt("2"), "old", budget.Reserve, 1), budget.ErrClock)
	apply(t, l, 2, event(k, "again", budget.Reserve, 1), budget.ErrTransition)
	apply(t, l, 2, event(k, "early", budget.Correct, 5), budget.ErrTransition)
	apply(t, l, 2, event(k, "estimate", budget.Estimate, 11), nil)
	apply(t, l, 2, event(k, "erase", budget.Release, 0), budget.ErrTransition)
	apply(t, l, 3, event(k, "bill", budget.Settle, 0), nil)
	apply(t, l, 4, event(k, "second-bill", budget.Settle, 1), budget.ErrTransition)
	apply(t, l, 4, event(k, "erase", budget.Release, 0), budget.ErrTransition)
	if b := balance(t, l, 1, 4); b.Day.RemainingCents() != 10 {
		t.Fatalf("zero settlement: %+v", b)
	}
}

func TestOverflowRollsBackReplacement(t *testing.T) {
	_, l := openTest(t, ":memory:")
	setCaps(t, l, 1, math.MaxInt64, math.MaxInt64)
	k := attempt("1")
	apply(t, l, 1, event(k, "a", budget.Reserve, math.MaxInt64-1), nil)
	apply(t, l, 1, event(attempt("2"), "b", budget.Reserve, 1), nil)
	apply(t, l, 1, event(attempt("3"), "c", budget.Reserve, 1), budget.ErrInsufficient)
	bill := event(k, "bill", budget.Settle, math.MaxInt64)
	apply(t, l, 2, bill, budget.ErrOverflow)
	if b := balance(t, l, 1, 2); b.Month.ReservedCents != math.MaxInt64 || b.Month.RemainingCents() != 0 {
		t.Fatalf("original reservation lost: %+v", b)
	}
	if h, err := l.History(t.Context(), k); err != nil || len(h) != 1 {
		t.Fatalf("failed operation persisted: %+v, %v", h, err)
	}
	apply(t, l, 1, event(attempt("2"), "free", budget.Release, 0), nil)
	apply(t, l, 2, bill, nil)
}

func TestLateReleaseDoesNotReopenOldPeriod(t *testing.T) {
	_, l := openTest(t, ":memory:")
	setCaps(t, l, 1, 100, 200)
	k := attempt("1")
	apply(t, l, 1, event(k, "first", budget.Reserve, 30), nil)
	apply(t, l, day, event(attempt("2"), "second", budget.Reserve, 40), nil)
	apply(t, l, day-1, event(k, "late-release", budget.Release, 0), nil)
	apply(t, l, day-1, event(attempt("3"), "stale", budget.Reserve, 10), budget.ErrClock)
	apply(t, l, day, event(k, "reuse", budget.Reserve, 10), budget.ErrTransition)
	if b := balance(t, l, 1, day); b.Day.RemainingCents() != 60 || b.Month.RemainingCents() != 160 {
		t.Fatalf("late release: %+v", b)
	}
}
