package spot

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
)

const (
	planned       = "planned"
	approved      = "approved"
	starting      = "starting"
	running       = "running"
	recovering    = "recovering"
	releasing     = "releasing"
	released      = "released"
	blocked       = "blocked"
	cleanupFailed = "cleanup_failed"

	pending        = "pending"
	inputs         = 3
	bootSeconds    = 30
	inputSeconds   = 60
	cleanupSeconds = 30
)

// Plan contains all variable terms of a simulated approval. The workload,
// price ceiling, private CPU profile and maximum duration are fixed.
type Plan struct {
	RequestID     string `json:"request_id"`
	Scenario      string `json:"scenario"`
	BudgetFen     int64  `json:"budget_fen"`
	AllowRecovery bool   `json:"allow_recovery"`
}

type Job struct {
	Plan
	Simulated     bool         `json:"simulated"`
	State         string       `json:"state"`
	Result        string       `json:"result"`
	Reason        string       `json:"reason,omitempty"`
	ReleaseStatus string       `json:"release_status"`
	Released      bool         `json:"released"`
	Frozen        bool         `json:"frozen"`
	CostFen       int64        `json:"cost_fen"`
	ReservedFen   int64        `json:"reserved_fen"`
	ApprovedAt    int64        `json:"approved_at"`
	Deadline      int64        `json:"deadline"`
	Quote         Quote        `json:"quote"`
	Attempts      []Attempt    `json:"attempts"`
	Checkpoints   []Checkpoint `json:"checkpoints"`
	Events        []Event      `json:"events"`
}

type Event struct {
	Seq     int    `json:"seq"`
	At      int64  `json:"at"`
	State   string `json:"state"`
	Kind    string `json:"kind"`
	Attempt int    `json:"attempt"`
	Done    int    `json:"done"`
	CostFen int64  `json:"cost_fen"`
}

type Checkpoint struct {
	Input   int    `json:"input"`
	Attempt int    `json:"attempt"`
	Digest  string `json:"digest"`
}

func (j *Job) mark(now int64, state, kind string) {
	j.State = state
	j.CostFen = j.estimate(now)
	j.Events = append(j.Events, Event{
		Seq: len(j.Events) + 1, At: now, State: state, Kind: kind,
		Attempt: len(j.Attempts), Done: len(j.Checkpoints), CostFen: j.CostFen,
	})
}

func (j *Job) terminal() bool {
	return j.State == released || j.State == blocked || j.State == cleanupFailed
}

var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// DemoPlan binds repeated invocations of one scenario in one directory to
// the same request. Different request IDs can be used through Submit.
func DemoPlan(scenario string) (Plan, error) {
	p := Plan{RequestID: "demo-" + scenario, Scenario: scenario, BudgetFen: taskLimit, AllowRecovery: true}
	switch scenario {
	case "success", "cancel", "preempt", "lost-reply", "cleanup-failed":
	case "over-budget":
		p.BudgetFen = 10
	default:
		return Plan{}, errors.New("spot: unknown scenario")
	}
	return p, nil
}

// Submit is idempotent by ID and the entire immutable plan.
func (l *Ledger) Submit(p Plan) (Job, error) {
	if _, err := DemoPlan(p.Scenario); err != nil {
		return Job{}, err
	}
	if !validID.MatchString(p.RequestID) || p.BudgetFen <= 0 || p.BudgetFen > taskLimit {
		return Job{}, errors.New("spot: invalid request ID or budget")
	}
	return l.transact(p.RequestID, func(w *world) error {
		if old := w.Jobs[p.RequestID]; old != nil {
			if old.Plan != p {
				return ErrConflict
			}
			return nil
		}
		j := &Job{Plan: p, Simulated: true, Result: pending, ReleaseStatus: "not_created",
			Attempts: []Attempt{}, Checkpoints: []Checkpoint{}, Quote: w.Offers[0].quote(w.Now)}
		j.mark(w.Now, planned, "plan_created")
		w.Jobs[p.RequestID] = j
		return nil
	})
}

// Approve records a simulated decision only for the exact submitted plan.
func (l *Ledger) Approve(p Plan) (Job, error) {
	return l.changeJob(p.RequestID, func(w *world, j *Job) error {
		if j.Plan != p {
			return ErrApproval
		}
		if j.State == planned {
			j.ApprovedAt = w.Now
			j.mark(w.Now, approved, "plan_approved")
		}
		return nil
	})
}

// Cancel durably stops new attempts. A late cancel keeps a completed result.
func (l *Ledger) Cancel(id string) (Job, error) {
	return l.changeJob(id, func(w *world, j *Job) error {
		if j.Result == pending {
			w.cancel(j)
		}
		return nil
	})
}

func (w *world) cancel(j *Job) {
	j.Result = "cancelled"
	j.mark(w.Now, j.State, "cancel_requested")
	if j.State != releasing && j.State != cleanupFailed {
		w.release(j)
	}
}

// Step advances at most one durable scheduling decision. It never approves
// a plan. A restarted caller can continue using only the request ID.
func (l *Ledger) Step(id string) (Job, error) {
	return l.changeJob(id, func(w *world, j *Job) error {
		switch j.State {
		case planned:
			return ErrApproval
		case approved:
			return w.prepare(j)
		case starting:
			if j.last().SentAt == 0 {
				if err := w.slot(j); err != nil {
					return err
				}
			}
			w.start(j)
		case running:
			w.run(j)
		case recovering:
			if j.ReleaseStatus == "unknown" {
				w.claim(j)
			} else {
				return w.prepare(j)
			}
		case releasing:
			w.verifyRelease(j)
		case released, blocked, cleanupFailed:
		default:
			return errors.New("spot: invalid job state")
		}
		return nil
	})
}

func (j *Job) checkpoint(input, attempt int) Checkpoint {
	// Deterministic stand-in for a verified, versioned input artifact.
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s/input-v1/%d/%d", j.RequestID, input, attempt)))
	return Checkpoint{input, attempt, fmt.Sprintf("%x", digest)}
}

func (j *Job) validCheckpoints() bool {
	for i, c := range j.Checkpoints {
		if c.Attempt < 1 || c.Attempt > len(j.Attempts) || c != j.checkpoint(i+1, c.Attempt) {
			return false
		}
	}
	return len(j.Checkpoints) <= inputs
}

func (w *world) run(j *Job) {
	a := j.last()
	vm := w.match(j)
	if vm == nil || vm.Status != "active" {
		w.freeze(j, "running_unconfirmed")
		return
	}
	if !j.validCheckpoints() {
		j.Result = "failed"
		j.Reason = "invalid_checkpoint"
		w.release(j)
		return
	}
	done := len(j.Checkpoints)
	switch {
	case j.Scenario == "cancel" && done == 1:
		w.cancel(j)
	case j.Scenario == "preempt" && done == 2 && a.Number == 1:
		j.mark(w.Now, recovering, "preempted")
		w.release(j)
	case done == inputs:
		j.Result = "succeeded"
		j.mark(w.Now, running, "result_verified")
		w.release(j)
	case !j.hasTime(w.Now, inputSeconds):
		j.Result = "failed"
		j.Reason = "deadline"
		w.release(j)
	default:
		w.Now += inputSeconds
		j.Checkpoints = append(j.Checkpoints, j.checkpoint(done+1, a.Number))
		j.mark(w.Now, running, "checkpoint_verified")
	}
}

// RunDemo supplies the simulated approval and runs until the scenario stops.
// An expected budget refusal or cleanup failure is itself a demo result.
func (l *Ledger) RunDemo(scenario string) (Job, error) {
	p, err := DemoPlan(scenario)
	if err != nil {
		return Job{}, err
	}
	j, err := l.Submit(p)
	if err == nil && j.State == planned {
		j, err = l.Approve(p)
	}
	for err == nil && !j.terminal() {
		j, err = l.Step(p.RequestID)
	}
	return j, err
}
