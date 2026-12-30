package budget_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"personal.assistant/settings/internal/budget"
)

func TestConcurrentReservations(t *testing.T) {
	// Two separate handles must coordinate through SQLite, even if neither
	// Ledger shares a Go mutex or connection pool with the other.
	path := filepath.Join(t.TempDir(), "concurrent.sqlite")
	_, first := openTest(t, path)
	_, second := openTest(t, path)
	setCaps(t, first, 1, 100, 500)
	setCaps(t, first, 2, 100, 100)
	ledgers := []*budget.Ledger{first, second}
	const n = 24
	type result struct {
		entry budget.Entry
		err   error
	}
	for _, user := range []int64{1, 2} {
		replay := user == 2
		start := make(chan struct{})
		results := make(chan result, n)
		for i := range n {
			go func() {
				l := ledgers[i%len(ledgers)]
				ev := event(attempt(fmt.Sprint(i)), fmt.Sprintf("hold-%d", i), budget.Reserve, 20)
				if replay {
					// All contenders use the same event ID on a different account.
					ev = event(attempt("shared"), "one", budget.Reserve, 100)
					ev.Key.UserID = 2
				}
				<-start
				entry, err := l.Apply(t.Context(), 42, ev)
				results <- result{entry, err}
			}()
		}
		close(start)
		var admitted, duplicates, denied int
		for range n {
			r := <-results
			switch {
			case errors.Is(r.err, budget.ErrInsufficient):
				denied++
			case r.err != nil:
				t.Errorf("apply: %v", r.err)
			case r.entry.Replayed:
				duplicates++
			default:
				admitted++
			}
		}
		t.Logf("simulated user %d: new=%d duplicate=%d denied=%d", user, admitted, duplicates, denied)
		if replay {
			if admitted != 1 || duplicates != n-1 || denied != 0 {
				t.Fatal("duplicate submission changed the decision")
			}
		} else if admitted != 5 || duplicates != 0 || denied != n-5 {
			t.Fatal("overspend or missed reservation")
		}
		if b := balance(t, second, user, 42); b.Day.ReservedCents != 100 || b.Month.ReservedCents != 100 {
			t.Fatalf("wrong committed total: %+v", b)
		}
	}
}

func TestRestartAndReplay(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "restart.sqlite")
	db, l := openTest(t, path)
	setCaps(t, l, 1, 100, 300)
	k, k2 := attempt("1"), attempt("2")
	hold := apply(t, l, 1, event(k, "first", budget.Reserve, 60), nil)
	denied := apply(t, l, 2, event(k2, "cannot-fit", budget.Reserve, 50), budget.ErrInsufficient)
	est := apply(t, l, 3, event(k, "usage", budget.Estimate, 30), nil)
	open := apply(t, l, 4, event(k2, "second", budget.Reserve, 20), nil)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, l = openTest(t, path)
	pending, err := l.Pending(ctx, 1)
	if err != nil || !slices.Equal(pending, []budget.Entry{est, open}) {
		t.Fatalf("pending after reopen = %+v, %v", pending, err)
	}
	if b := balance(t, l, 1, 5); b.Day.RemainingCents() != 50 || b.Month.RemainingCents() != 250 {
		t.Fatalf("wrong restored balance: %+v", b)
	}

	// The original rejection still stands even though the full amount would fit now.
	for _, original := range []budget.Entry{hold, denied, est, open} {
		var want error
		if original.DeniedBy != "" {
			want = budget.ErrInsufficient
		}
		got := apply(t, l, 5, original.Event, want)
		original.Replayed = true
		if got != original {
			t.Fatalf("replay = %+v, want %+v", got, original)
		}
	}
	for _, clash := range []budget.Event{
		event(k, "first", budget.Reserve, 61),
		event(k, "first", budget.Settle, 60),
		event(k2, "first", budget.Reserve, 60),
	} {
		apply(t, l, 5, clash, budget.ErrConflict)
	}
	// Changing caps must preserve unfinished attempts and the clock guard.
	setCaps(t, l, 1, 10, 10)
	apply(t, l, 3, event(k2, "stop", budget.Release, 0), budget.ErrClock)
	release := apply(t, l, 6, event(k2, "stop", budget.Release, 0), nil)
	bill := apply(t, l, 7, event(k, "bill", budget.Settle, 40), nil)
	for _, old := range []budget.Entry{hold, bill, release} {
		if got := apply(t, l, 1, old.Event, nil); !got.Replayed {
			t.Fatalf("lost replay after state transition: %+v", got)
		}
	}
	if b := balance(t, l, 1, 7); b.Day.RemainingCents() != -30 || b.Month.SettledCents != 40 {
		t.Fatalf("replay changed balance: %+v", b)
	}
	if h, err := l.History(ctx, k2); err != nil || !slices.Equal(h, []budget.Entry{denied, open, release}) {
		t.Fatalf("history = %+v, %v", h, err)
	}
	if pending, err := l.Pending(ctx, 1); err != nil || len(pending) != 0 {
		t.Fatalf("remaining entries: %+v, %v", pending, err)
	}
}
