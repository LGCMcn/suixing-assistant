package checkpoint

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func demoJob() Job {
	return Job{Owner: 21, Project: "模拟项目", Task: "demo-task", InputVersion: "v1"}
}

func wantErr(t *testing.T, got, expected error) {
	t.Helper()
	if !errors.Is(got, expected) {
		t.Fatalf("got error %v, want %v", got, expected)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	wantErr(t, err, nil)
}

func openTest(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	return s
}

func claim(t *testing.T, s *Store, j Job, step string, number int64) {
	t.Helper()
	ok, err := s.Start(t.Context(), j, step, number)
	if err != nil || !ok {
		t.Fatalf("start %s/%d = %v, %v", step, number, ok, err)
	}
}

func expect(t *testing.T, s *Store, j Job, actions ...Action) []Status {
	t.Helper()
	states, err := s.Recover(t.Context(), j)
	must(t, err)
	if len(states) != len(actions) {
		t.Fatalf("got %d steps, want %d", len(states), len(actions))
	}
	for i, a := range actions {
		if states[i].Action != a {
			t.Fatalf("step %d = %+v, want %s", i, states[i], a)
		}
	}
	return states
}

func TestResumeAfterTwoReceipts(t *testing.T) {
	ctx, dir, j := t.Context(), t.TempDir(), demoJob()
	s := openTest(t, dir)
	plan := []Step{{"file-B", Safe}, {"file-A", Safe}, {"file-C", Safe}}
	must(t, s.Register(ctx, j, plan))
	expect(t, s, j, Run, Wait, Wait)
	for _, step := range plan[:2] {
		claim(t, s, j, step.ID, 1)
		must(t, s.Complete(ctx, j, step.ID, 1, "demo-"+step.ID))
	}
	must(t, s.Close())

	s = openTest(t, dir)
	must(t, s.Register(ctx, j, plan))
	states := expect(t, s, j, Reuse, Reuse, Run)
	for i, step := range plan[:2] {
		a := states[i].Latest()
		if states[i].Step != step || a.Number != 1 || a.Receipt != "demo-"+step.ID || a.Updated <= 0 {
			t.Fatalf("lost committed result: %+v", states[i])
		}
		ok, err := s.Start(ctx, j, step.ID, 2)
		wantErr(t, err, ErrConflict)
		if ok {
			t.Fatal("already finished step was claimed")
		}
	}
	if states[2].Latest() != (Attempt{}) {
		t.Fatal("unexpected third attempt")
	}
	claim(t, s, j, "file-C", 2)
	must(t, s.Complete(ctx, j, "file-C", 2, "demo-file-C"))
	for _, state := range expect(t, s, j, Reuse, Reuse, Reuse) {
		if len(state.Attempts) != 1 || state.Latest().Receipt != "demo-"+state.ID {
			t.Fatalf("expected one receipt per file: %+v", state)
		}
	}
}

func TestReplayAndOutOfOrderEvents(t *testing.T) {
	ctx, j := t.Context(), demoJob()
	s := openTest(t, t.TempDir())
	plan := []Step{{"read", Safe}, {"merge", Safe}}
	must(t, s.Register(ctx, j, plan))
	wantErr(t, s.Register(ctx, j, []Step{plan[1], plan[0]}), ErrConflict)
	wantErr(t, s.Complete(ctx, j, "read", 1, "demo-early"), ErrConflict)
	wantErr(t, s.Progress(ctx, j, "read", 1, 1), ErrConflict)
	_, err := s.Start(ctx, j, "merge", 1)
	wantErr(t, err, ErrConflict)
	claim(t, s, j, "read", 1)
	must(t, s.Progress(ctx, j, "read", 1, 60))
	before := expect(t, s, j, Run, Wait)
	must(t, s.Progress(ctx, j, "read", 1, 60))
	ok, err := s.Start(ctx, j, "read", 1)
	must(t, err)
	if ok || !reflect.DeepEqual(before, expect(t, s, j, Run, Wait)) {
		t.Fatal("replay changed progress")
	}
	wantErr(t, s.Progress(ctx, j, "read", 1, 30), ErrConflict)
	wantErr(t, s.Complete(ctx, j, "read", 2, "demo-future"), ErrConflict)
	must(t, s.Progress(ctx, j, "read", 1, 100))
	expect(t, s, j, Run, Wait)

	claim(t, s, j, "read", 2)
	must(t, s.Progress(ctx, j, "read", 2, 5))
	_, err = s.Start(ctx, j, "read", 1)
	wantErr(t, err, ErrConflict)
	wantErr(t, s.Complete(ctx, j, "read", 1, "demo-late"), ErrConflict)
	wantErr(t, s.Progress(ctx, j, "read", 1, 100), ErrConflict)
	attempts := expect(t, s, j, Run, Wait)[0].Attempts
	if len(attempts) != 2 || attempts[0].Progress != 100 || attempts[0].Receipt != "" || attempts[1].Progress != 5 {
		t.Fatalf("bad attempt history: %+v", attempts)
	}
	must(t, s.Complete(ctx, j, "read", 2, "demo-final"))
	before = expect(t, s, j, Reuse, Run)
	must(t, s.Complete(ctx, j, "read", 2, "demo-final"))
	wantErr(t, s.Complete(ctx, j, "read", 2, "demo-other"), ErrConflict)
	wantErr(t, s.Progress(ctx, j, "read", 2, 40), ErrConflict)
	_, err = s.Start(ctx, j, "merge", 1)
	wantErr(t, err, ErrConflict)
	if !reflect.DeepEqual(before, expect(t, s, j, Reuse, Run)) {
		t.Fatal("receipt overwritten")
	}
	claim(t, s, j, "merge", 2)
	must(t, s.Complete(ctx, j, "read", 2, "demo-final"))
	expect(t, s, j, Reuse, Run)
}

func TestExternalNeedsManualReview(t *testing.T) {
	ctx, dir, j := t.Context(), t.TempDir(), demoJob()
	s := openTest(t, dir)
	plan := []Step{{"send", External}, {"archive", Safe}}
	must(t, s.Register(ctx, j, plan))
	expect(t, s, j, Review, Wait)
	_, err := s.Start(ctx, j, "send", 1)
	wantErr(t, err, ErrReview)
	ok, err := s.StartExternal(ctx, j, "send", 1)
	must(t, err)
	if !ok {
		t.Fatal("first authorized claim failed")
	}
	must(t, s.Progress(ctx, j, "send", 1, 100))
	must(t, s.Close())

	s = openTest(t, dir)
	states := expect(t, s, j, Review, Wait)
	if a := states[0].Latest(); a.Progress != 100 || a.Receipt != "" {
		t.Fatalf("unexpected attempt: %+v", a)
	}
	ok, err = s.StartExternal(ctx, j, "send", 1)
	must(t, err)
	if ok {
		t.Fatal("repeated external dispatch")
	}
	_, err = s.StartExternal(ctx, j, "send", 2)
	wantErr(t, err, ErrReview)
	_, err = s.Start(ctx, j, "send", 2)
	wantErr(t, err, ErrReview)
	_, err = s.Start(ctx, j, "archive", 2)
	wantErr(t, err, ErrConflict)
	wantErr(t, s.Register(ctx, j, []Step{{"send", Safe}, plan[1]}), ErrConflict)
	wantErr(t, s.Complete(ctx, j, "send", 1, " "), ErrInvalid)
	wantErr(t, s.Complete(ctx, j, "send", 2, "demo-other-attempt"), ErrConflict)
	expect(t, s, j, Review, Wait)

	// The simulated operator verifies the original external receipt.
	must(t, s.Complete(ctx, j, "send", 1, "demo-verified"))
	must(t, s.Close())
	s = openTest(t, dir)
	expect(t, s, j, Reuse, Run)
	_, err = s.StartExternal(ctx, j, "send", 2)
	wantErr(t, err, ErrConflict)
	claim(t, s, j, "archive", 2)
}

func TestIsolation(t *testing.T) {
	ctx, j := t.Context(), demoJob()
	s := openTest(t, t.TempDir())
	plan := []Step{{"one", Safe}}
	must(t, s.Register(ctx, j, plan))
	claim(t, s, j, "one", 1)
	must(t, s.Complete(ctx, j, "one", 1, "demo-original"))
	for i := range 4 {
		other := j
		switch i {
		case 0:
			other.Owner++
		case 1:
			other.Project += "2"
		case 2:
			other.Task += "2"
		case 3:
			other.InputVersion = "v2"
		}
		states, err := s.Recover(ctx, other)
		wantErr(t, err, ErrNotFound)
		if states != nil {
			t.Fatal("returned foreign history")
		}
		_, err = s.Start(ctx, other, "one", 1)
		wantErr(t, err, ErrNotFound)
		wantErr(t, s.Complete(ctx, other, "one", 1, "demo-other"), ErrNotFound)
		must(t, s.Register(ctx, other, plan))
		if len(expect(t, s, other, Run)[0].Attempts) != 0 {
			t.Fatal("attempt leaked between jobs")
		}
		claim(t, s, other, "one", 1)
		must(t, s.Progress(ctx, other, "one", 1, 45))
	}
	if got := expect(t, s, j, Reuse)[0].Latest().Receipt; got != "demo-original" {
		t.Fatalf("changed original receipt: %q", got)
	}
}

func TestInvalidInputAndCancellation(t *testing.T) {
	ctx, j := t.Context(), demoJob()
	for _, dir := range []string{"", ".", ":memory:"} {
		_, err := Open(dir)
		wantErr(t, err, ErrInvalid)
	}
	s := openTest(t, t.TempDir())
	for _, plan := range [][]Step{nil, {{"x", Safe}, {"x", External}}, {{"x", ""}}, {{"", Safe}}} {
		wantErr(t, s.Register(ctx, j, plan), ErrInvalid)
	}
	for _, invalid := range []string{"", " a", "\x00", "\xff", strings.Repeat("z", 257)} {
		bad := j
		bad.InputVersion = invalid
		_, err := s.Recover(ctx, bad)
		wantErr(t, err, ErrInvalid)
	}
	wantErr(t, s.Register(ctx, Job{}, []Step{{"x", Safe}}), ErrInvalid)
	must(t, s.Register(ctx, j, []Step{{"x", Safe}}))
	_, err := s.Start(ctx, j, "x", 0)
	wantErr(t, err, ErrInvalid)
	_, err = s.Start(ctx, j, "other", 1)
	wantErr(t, err, ErrNotFound)
	_, err = s.StartExternal(ctx, j, "x", 1)
	wantErr(t, err, ErrConflict)
	wantErr(t, s.Progress(ctx, j, "x", 1, -1), ErrInvalid)
	wantErr(t, s.Progress(ctx, j, "x", 1, 101), ErrInvalid)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ok, err := s.Start(canceled, j, "x", 1)
	wantErr(t, err, context.Canceled)
	if ok || len(expect(t, s, j, Run)[0].Attempts) != 0 {
		t.Fatal("claim after cancellation")
	}
}
