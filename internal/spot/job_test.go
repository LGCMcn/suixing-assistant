package spot

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

const epoch int64 = 1_800_000_000

type fixture struct {
	*Ledger
	t *testing.T
}

func openTest(t *testing.T, dir string) fixture {
	t.Helper()
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.now = func() int64 { return epoch }
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture{l, t}
}

func (f fixture) must(j Job, err error) Job {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}

func (f fixture) plan(scenario string) Plan {
	f.t.Helper()
	p, err := DemoPlan(scenario)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f fixture) approve(p Plan) Job {
	f.t.Helper()
	f.must(f.Submit(p))
	return f.must(f.Approve(p))
}

func (f fixture) until(j Job, kind string) Job {
	f.t.Helper()
	for range 20 {
		if j.Events[len(j.Events)-1].Kind == kind {
			return j
		}
		if j.terminal() {
			break
		}
		j = f.must(f.Step(j.RequestID))
	}
	f.t.Fatalf("missing %s in %+v", kind, j.Events)
	return Job{}
}

func count(j Job, kind string) int {
	n := 0
	for _, e := range j.Events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func TestScenarios(t *testing.T) {
	for _, tc := range []struct {
		name, result, release string
		attempts, done        int
		cost, hold            int64
	}{
		{"success", "succeeded", released, 1, 3, 8, 0},
		{"cancel", "cancelled", released, 1, 1, 4, 0},
		{"preempt", "succeeded", released, 2, 3, 10, 0},
		{"lost-reply", "succeeded", released, 1, 3, 8, 0},
		{"over-budget", blocked, "not_created", 0, 0, 0, 0},
		{"cleanup-failed", "succeeded", cleanupFailed, 1, 3, 7, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openTest(t, t.TempDir())
			j := f.must(f.RunDemo(tc.name))
			if !j.Simulated || j.Result != tc.result || j.ReleaseStatus != tc.release ||
				j.Released != (tc.release == released) || j.Frozen != (tc.release == cleanupFailed) ||
				len(j.Attempts) != tc.attempts || len(j.Checkpoints) != tc.done ||
				j.CostFen != tc.cost || j.ReservedFen != tc.hold {
				t.Fatalf("unexpected result: %+v", j)
			}
			for i, e := range j.Events {
				if e.Seq != i+1 || e.At < epoch || (i > 0 && (e.At < j.Events[i-1].At || e.CostFen < j.Events[i-1].CostFen)) {
					t.Fatalf("out of sequence: %+v", e)
				}
			}
			if again := f.must(f.RunDemo(tc.name)); !reflect.DeepEqual(again, j) {
				t.Fatal("replay changed the job")
			}
		})
	}
}

func TestExplicitApprovalAndReadIsolation(t *testing.T) {
	f := openTest(t, t.TempDir())
	p := f.plan("success")
	j := f.must(f.Submit(p))
	if _, err := f.Step(p.RequestID); !errors.Is(err, ErrApproval) {
		t.Fatal(err)
	}
	altered := p
	altered.BudgetFen--
	if _, err := f.Submit(altered); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := f.Approve(altered); !errors.Is(err, ErrApproval) {
		t.Fatal(err)
	}
	for range 50 {
		snapshot := f.must(f.Get(p.RequestID))
		if snapshot.State != planned || len(snapshot.Attempts) != 0 || !reflect.DeepEqual(snapshot, j) {
			t.Fatal("read advanced job")
		}
		snapshot.Events[0].Kind = "edited"
	}
	if _, err := f.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	f.must(f.Approve(p))
	j = f.must(f.Approve(p))
	if count(j, "plan_approved") != 1 || j.ApprovedAt != epoch {
		t.Fatal(j.Events)
	}
}

// Two independent handles use the database lock, not a shared Go mutex.
func TestTwentyConcurrentReplays(t *testing.T) {
	dir := t.TempDir()
	a, b := openTest(t, dir), openTest(t, dir)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 20 {
		l := []*Ledger{a.Ledger, b.Ledger}[i%2]
		wg.Go(func() {
			<-start
			j, err := l.RunDemo("lost-reply")
			if err != nil || j.Result != "succeeded" || !j.Released || j.CostFen != 8 {
				t.Errorf("unexpected replay: %v %+v", err, j)
			}
		})
	}
	close(start)
	wg.Wait()
	p := a.plan("lost-reply")
	a.must(a.transact(p.RequestID, func(w *world) error {
		j := w.Jobs[p.RequestID]
		if len(w.Jobs) != 1 || len(w.Fleet) != 1 || len(j.Attempts) != 1 ||
			count(*j, "intent_saved") != 1 || count(*j, "instance_claimed") != 1 ||
			count(*j, "release_verified") != 1 || count(*j, "result_verified") != 1 ||
			w.Fleet[0].ID != j.last().InstanceID || w.Fleet[0].Status != "terminated" {
			t.Fatalf("duplicate or unclaimed: %+v", w)
		}
		return nil
	}))
}

func TestDifferentRequestsCompeteForOneSlot(t *testing.T) {
	dir := t.TempDir()
	a, b := openTest(t, dir), openTest(t, dir)
	first := a.approve(a.plan("success"))
	second := b.approve(b.plan("preempt"))
	start := make(chan struct{})
	results := make(chan error, 2)
	advance := func(l *Ledger, id string) {
		<-start
		_, err := l.Step(id)
		results <- err
	}
	go advance(a.Ledger, first.RequestID)
	go advance(b.Ledger, second.RequestID)
	close(start)
	x, y := <-results, <-results
	if !(x == nil && errors.Is(y, ErrBusy) || y == nil && errors.Is(x, ErrBusy)) {
		t.Fatalf("expected one scheduler to win, got %v, %v", x, y)
	}
	first = a.must(a.Get(first.RequestID))
	second = b.must(b.Get(second.RequestID))
	if len(first.Attempts)+len(second.Attempts) != 1 || first.ReservedFen+second.ReservedFen != maxHold {
		t.Fatalf("slot mismatch: %+v %+v", first, second)
	}
}

func TestRestartEachDecision(t *testing.T) {
	for _, scenario := range []string{"lost-reply", "preempt"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			f := openTest(t, dir)
			j := f.approve(f.plan(scenario))
			other := f.approve(f.plan("success"))
			for range 20 {
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				f = openTest(t, dir)
				if saved := f.must(f.Get(j.RequestID)); !reflect.DeepEqual(saved, j) {
					t.Fatal("restart changed snapshot")
				}
				if j.terminal() {
					break
				}
				if j.ReservedFen > 0 {
					if _, err := f.Step(other.RequestID); !errors.Is(err, ErrBusy) {
						t.Fatalf("occupied slot: %v", err)
					}
				}
				j = f.must(f.Step(j.RequestID))
				if j.ReleaseStatus == "unknown" && (j.last().InstanceID != "" || j.last().SentAt == 0) {
					t.Fatal("lost reply must leave an unbound purchase")
				}
			}
			if !j.Released || j.Result != "succeeded" || count(j, "result_verified") != 1 {
				t.Fatal(j.Events)
			}
			if scenario == "lost-reply" {
				if len(j.Attempts) != 1 || count(j, "instance_claimed") != 1 {
					t.Fatal(j.Events)
				}
			} else {
				if len(j.Attempts) != 2 || len(j.Checkpoints) != 3 || !j.validCheckpoints() {
					t.Fatal(j.Events)
				}
				a, b := j.Attempts[0], j.Attempts[1]
				if a.Deadline != b.Deadline || a.IntentID == b.IntentID || a.ReleasedAt == 0 || a.ReleasedAt > b.SentAt ||
					j.Checkpoints[0].Attempt != 1 || j.Checkpoints[1].Attempt != 1 || j.Checkpoints[2].Attempt != 2 {
					t.Fatalf("invalid resume: %+v", j)
				}
			}
			if next := f.must(f.Step(other.RequestID)); next.State != starting {
				t.Fatal(next.Events)
			}
		})
	}
}

func TestCancelBoundaries(t *testing.T) {
	for _, tc := range []struct {
		scenario, at string
		sent         bool
	}{
		{"success", "plan_created", false}, {"success", "plan_approved", false},
		{"success", "intent_saved", false}, {"success", "instance_bound", true},
		{"lost-reply", "reply_lost", true}, {"success", "executor_ready", true},
		{"preempt", "release_requested", true}, {"preempt", "resume_pending", true},
	} {
		t.Run(tc.at, func(t *testing.T) {
			dir := t.TempDir()
			f := openTest(t, dir)
			p := f.plan(tc.scenario)
			j := f.must(f.Submit(p))
			if tc.at != "plan_created" {
				j = f.until(f.must(f.Approve(p)), tc.at)
			}
			f.must(f.Cancel(j.RequestID))
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			f = openTest(t, dir)
			f.must(f.Cancel(j.RequestID))
			j = f.must(f.RunDemo(tc.scenario))
			if j.Result != "cancelled" || j.Released != tc.sent || j.ReservedFen != 0 || len(j.Attempts) > 1 ||
				count(j, "cancel_requested") != 1 || count(j, "result_verified") != 0 ||
				(!tc.sent && (j.CostFen != 0 || j.ReleaseStatus != "not_created")) {
				t.Fatal(j)
			}
		})
	}
}
