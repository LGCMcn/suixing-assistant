// Package checkpoint records ordered local job steps. It never executes a step.
package checkpoint

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid      = errors.New("checkpoint: invalid job, plan or event")
	ErrNotFound     = errors.New("checkpoint: job or step not found")
	ErrConflict     = errors.New("checkpoint: conflicting or out-of-order event")
	ErrReview       = errors.New("checkpoint: external step requires verification")
	ErrIncompatible = errors.New("checkpoint: unsupported or inconsistent history")
)

// Job identifies one immutable input and plan. Owner comes from the trusted caller.
type Job struct {
	Owner                       int64
	Project, Task, InputVersion string
}

type Policy string

const (
	Safe     Policy = "safe"
	External Policy = "external"
)

// Step IDs are unique within a job. Only Safe steps can be retried.
type Step struct {
	ID     string
	Policy Policy
}

// Attempt records the latest progress for one execution, including superseded ones.
// Only a nonempty Receipt proves success. Updated is Unix time in seconds.
type Attempt struct {
	Number   int64
	Progress int
	Receipt  string
	Updated  int64
}

type Action string

const (
	Reuse  Action = "reuse"  // Keep the verified result.
	Run    Action = "run"    // Safe to schedule once the previous worker has stopped.
	Review Action = "review" // Require explicit approval or reconcile a missing receipt.
	Wait   Action = "wait"   // A prerequisite has not finished.
)

// Status is a detached snapshot. Attempts are ordered by increasing number.
type Status struct {
	Step
	Action   Action
	Attempts []Attempt
}

// Latest returns the zero value for a step that has never started.
func (s Status) Latest() Attempt {
	if len(s.Attempts) == 0 {
		return Attempt{}
	}
	return s.Attempts[len(s.Attempts)-1]
}

func validID(v string) bool {
	return v != "" && len(v) <= 256 && utf8.ValidString(v) &&
		strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0
}

func (j Job) valid() bool {
	return j.Owner > 0 && validID(j.Project) && validID(j.Task) && validID(j.InputVersion)
}

func validPlan(plan []Step) bool {
	if len(plan) == 0 {
		return false
	}
	seen := make(map[string]bool, len(plan))
	for _, step := range plan {
		if !validID(step.ID) || seen[step.ID] || (step.Policy != Safe && step.Policy != External) {
			return false
		}
		seen[step.ID] = true
	}
	return true
}

// decide checks the whole sequence before exposing any runnable work.
func decide(steps []Status) error {
	var previous int64
	blocked := false
	for i := range steps {
		s := &steps[i]
		if blocked {
			if len(s.Attempts) != 0 {
				return ErrIncompatible
			}
			s.Action = Wait
			continue
		}
		for n, a := range s.Attempts {
			if a.Number <= 0 || a.Number < previous || a.Progress < 0 || a.Progress > 100 ||
				(a.Receipt != "" && (a.Progress != 100 || !validID(a.Receipt))) {
				return ErrIncompatible
			}
			// A new attempt can only supersede an unfinished safe attempt.
			if n > 0 && (s.Policy != Safe || a.Number == previous || s.Attempts[n-1].Receipt != "") {
				return ErrIncompatible
			}
			previous = a.Number
		}
		if s.Latest().Receipt != "" {
			s.Action = Reuse
			continue
		}
		blocked = true
		if s.Policy == Safe {
			s.Action = Run
		} else {
			s.Action = Review
		}
	}
	return nil
}

// Start claims a safe step. Dispatch only on (true, nil). Replaying the same
// claim returns (false, nil), even if its receipt has since arrived.
func (s *Store) Start(ctx context.Context, job Job, step string, number int64) (bool, error) {
	return s.start(ctx, job, step, number, Safe)
}

// StartExternal records the first explicitly authorized external intent before
// dispatch. There is no second dispatch while the outcome is unknown.
func (s *Store) StartExternal(ctx context.Context, job Job, step string, number int64) (bool, error) {
	return s.start(ctx, job, step, number, External)
}

func (s *Store) start(ctx context.Context, job Job, step string, number int64, policy Policy) (bool, error) {
	return s.change(ctx, job, step, number, func(state Status) (Attempt, error) {
		last := state.Latest()
		if state.Policy != policy {
			if state.Policy == External {
				return Attempt{}, ErrReview
			}
			return Attempt{}, ErrConflict
		}
		if number == last.Number {
			return last, nil
		}
		if last.Receipt != "" {
			return Attempt{}, ErrConflict
		}
		if policy == External && last.Number != 0 {
			return Attempt{}, ErrReview
		}
		return Attempt{Number: number}, nil
	})
}

// Progress is monotone within one attempt. Even 100 is not a success receipt.
func (s *Store) Progress(ctx context.Context, job Job, step string, number int64, percent int) error {
	if percent < 0 || percent > 100 {
		return ErrInvalid
	}
	_, err := s.change(ctx, job, step, number, func(state Status) (Attempt, error) {
		a := state.Latest()
		if a.Number != number || percent < a.Progress || a.Receipt != "" {
			return Attempt{}, ErrConflict
		}
		a.Progress = percent
		return a, nil
	})
	return err
}

// Complete attaches a verified opaque receipt ID to the current attempt.
// After manual reconciliation use the original external attempt number.
func (s *Store) Complete(ctx context.Context, job Job, step string, number int64, receipt string) error {
	if !validID(receipt) {
		return ErrInvalid
	}
	_, err := s.change(ctx, job, step, number, func(state Status) (Attempt, error) {
		a := state.Latest()
		if a.Number != number || (a.Receipt != "" && a.Receipt != receipt) {
			return Attempt{}, ErrConflict
		}
		a.Progress = 100
		a.Receipt = receipt
		return a, nil
	})
	return err
}
