package spot

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// Only tests edit the simulated inventory or checkpoint store directly.
func (f fixture) inject(j Job, change func(*world, *Job)) Job {
	f.t.Helper()
	return f.must(f.changeJob(j.RequestID, func(w *world, stored *Job) error {
		change(w, stored)
		return nil
	}))
}

func TestQuoteAndStock(t *testing.T) {
	t.Run("expires_at_boundary", func(t *testing.T) {
		f := openTest(t, t.TempDir())
		j := f.approve(f.plan("success"))
		f.now = func() int64 { return epoch + quoteTTL }
		j = f.must(f.Step(j.RequestID))
		if count(j, "requote") != 1 || j.last().Quote.IssuedAt != epoch+quoteTTL {
			t.Fatal(j)
		}
	})
	t.Run("only_explicit_shortage_switches_zones", func(t *testing.T) {
		f := openTest(t, t.TempDir())
		j := f.approve(f.plan("success"))
		f.inject(j, func(w *world, _ *Job) { w.Offers[0].InStock = false })
		j = f.must(f.RunDemo("success"))
		if !j.Released || count(j, "out_of_stock") != 1 || len(j.Attempts) != 1 ||
			j.last().Quote.Zone != "sim-b" || j.last().Quote.ChargeType != "SPOTPAID" {
			t.Fatal(j)
		}
	})
	t.Run("no_stock", func(t *testing.T) {
		f := openTest(t, t.TempDir())
		j := f.approve(f.plan("success"))
		f.inject(j, func(w *world, _ *Job) {
			for i := range w.Offers {
				w.Offers[i].InStock = false
			}
		})
		j = f.must(f.RunDemo("success"))
		if j.Reason != "stock_exhausted" || count(j, "out_of_stock") != 3 || len(j.Attempts) > 0 ||
			j.CostFen != 0 || j.ReservedFen != 0 {
			t.Fatal(j)
		}
	})
	t.Run("over_bid", func(t *testing.T) {
		f := openTest(t, t.TempDir())
		j := f.approve(f.plan("success"))
		f.inject(j, func(w *world, _ *Job) { w.Now += quoteTTL; w.Offers[0].HourlyFen++ })
		j = f.must(f.RunDemo("success"))
		if j.Reason != "invalid_quote" || len(j.Attempts) > 0 {
			t.Fatal(j)
		}
	})
	for _, fault := range []string{"expired", "unknown_price", "stock_changed", "wrong_charge_type"} {
		t.Run("after_preflight_"+fault, func(t *testing.T) {
			f := openTest(t, t.TempDir())
			j := f.until(f.approve(f.plan("success")), "intent_saved")
			f.inject(j, func(w *world, j *Job) {
				switch fault {
				case "expired":
					w.Now = j.Quote.ExpiresAt
				case "unknown_price":
					w.Offers[0].HourlyFen = 0
				case "stock_changed":
					w.Offers[0].InStock = false
				case "wrong_charge_type":
					j.Quote.ChargeType = "on-demand"
					j.last().Quote = j.Quote
				}
			})
			j = f.must(f.RunDemo("success"))
			if j.State != blocked || j.ReservedFen != 0 || j.CostFen != 0 ||
				len(j.Attempts) != 1 || j.last().SentAt != 0 || j.ReleaseStatus != "not_created" {
				t.Fatal(j)
			}
		})
	}
}

func TestLostReplyNeedsOneMatchingLease(t *testing.T) {
	for _, fault := range []string{"missing", "wrong_owner", "ambiguous", "wrong_deadline"} {
		t.Run(fault, func(t *testing.T) {
			f := openTest(t, t.TempDir())
			j := f.until(f.approve(f.plan("lost-reply")), "reply_lost")
			var original machine
			f.inject(j, func(w *world, _ *Job) {
				original = w.Fleet[0]
				switch fault {
				case "missing":
					w.Fleet = []machine{}
				case "wrong_owner":
					w.Fleet[0].Owner = "unrelated"
				case "ambiguous":
					w.Fleet = append(w.Fleet, original)
					w.Fleet[1].ID = "other"
				case "wrong_deadline":
					w.Fleet[0].Deadline++
				}
			})
			j = f.must(f.Step(j.RequestID))
			if !j.Frozen || j.Released || j.ReservedFen == 0 || j.last().InstanceID != "" ||
				count(j, "release_requested") != 0 || count(j, "intent_saved") != 1 {
				t.Fatal(j)
			}
			j = f.must(f.RetryCleanup(j.RequestID))
			if !j.Frozen || count(j, "release_requested") != 0 {
				t.Fatal(j)
			}
			f.inject(j, func(w *world, _ *Job) { w.Fleet = []machine{original} })
			j = f.must(f.RetryCleanup(j.RequestID))
			if !j.Frozen || j.State != releasing || j.last().InstanceID != original.ID {
				t.Fatal(j)
			}
			j = f.must(f.Step(j.RequestID))
			if !j.Released || j.Frozen || j.Result != "failed" {
				t.Fatal(j)
			}
		})
	}
}

func TestCancelLostReplyAfterProviderTermination(t *testing.T) {
	f := openTest(t, t.TempDir())
	j := f.until(f.approve(f.plan("lost-reply")), "reply_lost")
	f.inject(j, func(w *world, _ *Job) { w.Fleet[0].Status = "terminated" })
	j = f.must(f.Cancel(j.RequestID))
	if j.State != releasing || j.Released || count(j, "release_requested") != 0 {
		t.Fatal(j)
	}
	j = f.must(f.Step(j.RequestID))
	if !j.Released || j.Result != "cancelled" || count(j, "instance_claimed") != 1 {
		t.Fatal(j)
	}
}

func TestBrokenLedgerIsNotReset(t *testing.T) {
	for _, damage := range []string{"DELETE FROM simulation", "UPDATE simulation SET snapshot='{}'"} {
		dir := t.TempDir()
		f := openTest(t, dir)
		f.must(f.RunDemo("cleanup-failed"))
		if _, err := f.db.Exec(damage); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		f = openTest(t, dir)
		if _, err := f.RunDemo("success"); err == nil {
			t.Fatal("accepted an incomplete ledger after restart")
		}
	}
}

func TestCleanupFreezeSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	f := openTest(t, dir)
	j := f.must(f.RunDemo("cleanup-failed"))
	if j.Result != "succeeded" || j.State != cleanupFailed || j.Released || !j.Frozen || j.ReservedFen != maxHold {
		t.Fatal(j)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f = openTest(t, dir)
	other := f.approve(f.plan("success"))
	assertFrozen := func() {
		t.Helper()
		if _, err := f.Step(other.RequestID); !errors.Is(err, ErrFrozen) {
			t.Fatalf("new purchase not frozen: %v", err)
		}
		if next := f.must(f.Get(other.RequestID)); len(next.Attempts) > 0 {
			t.Fatal(next)
		}
	}
	assertFrozen()
	if got := f.must(f.Cancel(j.RequestID)); !reflect.DeepEqual(got, j) {
		t.Fatal("late cancel changed result")
	}
	j = f.must(f.RetryCleanup(j.RequestID))
	if j.State != releasing || j.Released || !j.Frozen || j.ReservedFen != maxHold {
		t.Fatal(j)
	}
	assertFrozen()
	j = f.must(f.Step(j.RequestID))
	if j.Result != "succeeded" || !j.Released || j.Frozen || j.ReservedFen != 0 || j.CostFen != 8 || len(j.Attempts) != 1 {
		t.Fatal(j)
	}
	if next := f.must(f.RunDemo("success")); !next.Released {
		t.Fatal(next)
	}
}

func TestReleaseRequiresTerminalObservation(t *testing.T) {
	for _, status := range []string{"stopped", "shutdown", "terminating", "missing", "changed_id"} {
		t.Run(status, func(t *testing.T) {
			f := openTest(t, t.TempDir())
			j := f.until(f.approve(f.plan("success")), "release_requested")
			if j.Released || j.ReservedFen == 0 || j.Result != "succeeded" || j.State != releasing {
				t.Fatal(j)
			}
			f.inject(j, func(w *world, _ *Job) {
				switch status {
				case "missing":
					w.Fleet = []machine{}
				case "changed_id":
					w.Fleet[0].ID = "other"
				default:
					w.Fleet[0].Status = status
					w.Fleet[0].TerminatesAt = 0
				}
			})
			j = f.must(f.Step(j.RequestID))
			if !j.Frozen || j.Released || j.ReservedFen == 0 || j.Result != "succeeded" ||
				count(j, "release_verified") != 0 {
				t.Fatal(j)
			}
		})
	}
}

func TestNoUnsafeResume(t *testing.T) {
	for _, fault := range []string{"disallowed", "corrupt_checkpoint", "late", "no_stock"} {
		t.Run(fault, func(t *testing.T) {
			f := openTest(t, t.TempDir())
			p := f.plan("preempt")
			p.AllowRecovery = fault != "disallowed"
			j := f.until(f.approve(p), "resume_pending")
			f.inject(j, func(w *world, j *Job) {
				switch fault {
				case "corrupt_checkpoint":
					j.Checkpoints[0].Digest = "changed"
				case "late":
					w.Now = j.Deadline - 60
				case "no_stock":
					for i := range w.Offers {
						w.Offers[i].InStock = false
					}
				}
			})
			j = f.must(f.Step(j.RequestID))
			if j.State != blocked || !j.Released || j.ReservedFen != 0 || len(j.Attempts) != 1 ||
				j.CostFen != 6 || count(j, "result_verified") != 0 {
				t.Fatal(j)
			}
		})
	}
}

func TestFailuresStillRelease(t *testing.T) {
	for _, at := range []string{"instance_bound", "executor_ready", "checkpoint_verified"} {
		t.Run(at, func(t *testing.T) {
			f := openTest(t, t.TempDir())
			j := f.until(f.approve(f.plan("success")), at)
			f.inject(j, func(w *world, j *Job) {
				switch at {
				case "instance_bound":
					w.Now += 180
				case "executor_ready":
					w.Now = j.Deadline - 60
				case "checkpoint_verified":
					j.Checkpoints[0].Digest = "corrupt"
				}
			})
			j = f.must(f.RunDemo("success"))
			if j.Result != "failed" || !j.Released || j.ReservedFen != 0 || count(j, "release_verified") != 1 {
				t.Fatal(j)
			}
		})
	}
}

func TestBudgetPeriods(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 1, 0, time.UTC).Unix()
	for _, tc := range []struct {
		name            string
		at, spent, hold int64
		allow           bool
	}{
		{"daily_exact", now, dayLimit - maxHold, 0, true},
		{"daily_excess", now, dayLimit - maxHold + 1, 0, false},
		{"monthly_exact", now - 2, monthLimit - maxHold, 0, true},
		{"monthly_excess", now - 2, monthLimit - maxHold + 1, 0, false},
		{"previous_month", now - 31*86400, monthLimit, 0, true},
		{"carried_hold", now - 31*86400, 10, dayLimit - maxHold + 1, false},
		{"no_double_count", now, 100, dayLimit - maxHold, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := world{Now: now, Jobs: map[string]*Job{"older": {
				CostFen: tc.spent, ReservedFen: tc.hold, Events: []Event{{At: tc.at}},
			}}}
			if got := w.budget(&Job{Plan: Plan{BudgetFen: maxHold}}); got != tc.allow {
				t.Fatalf("budget allowed=%t", got)
			}
		})
	}
}
