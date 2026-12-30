package spot

import (
	"fmt"
	"time"
)

const (
	taskLimit  = 100 // fen
	dayLimit   = 500
	monthLimit = 5000
	maxRate    = 120 // simulated fen/hour, including disk
	lifetime   = 900
	quoteTTL   = 60
	maxHold    = (maxRate*lifetime + 3599) / 3600
)

type offer struct {
	Zone      string
	HourlyFen int64
	InStock   bool
}

type Quote struct {
	Zone       string `json:"zone"`
	Profile    string `json:"profile"`
	ChargeType string `json:"charge_type"`
	HourlyFen  int64  `json:"hourly_fen"`
	IssuedAt   int64  `json:"issued_at"`
	ExpiresAt  int64  `json:"expires_at"`
}

func (o offer) quote(now int64) Quote {
	return Quote{o.Zone, "cpu-small", "SPOTPAID", o.HourlyFen, now, now + quoteTTL}
}

func (q Quote) valid(now int64) bool {
	return q.ChargeType == "SPOTPAID" && q.Profile == "cpu-small" &&
		(q.Zone == "sim-a" || q.Zone == "sim-b" || q.Zone == "sim-c") &&
		q.HourlyFen > 0 && q.HourlyFen <= maxRate &&
		q.IssuedAt <= now && now < q.ExpiresAt && q.ExpiresAt == q.IssuedAt+quoteTTL
}

// Attempt is the immutable purchase intent and lease, followed by the
// observed dispatch, binding and release. A missing binding is not a retry.
type Attempt struct {
	Number     int    `json:"number"`
	IntentID   string `json:"intent_id"`
	Quote      Quote  `json:"quote"`
	Deadline   int64  `json:"deadline"`
	SentAt     int64  `json:"sent_at,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	ReleasedAt int64  `json:"released_at,omitempty"`
}

func (j *Job) last() *Attempt { return &j.Attempts[len(j.Attempts)-1] }

// Sum fen-seconds for all leases before rounding up to integer fen.
func (j *Job) estimate(now int64) int64 {
	var total int64
	for _, a := range j.Attempts {
		if a.SentAt == 0 {
			continue
		}
		end := a.ReleasedAt
		if end == 0 {
			end = now
		}
		total += max(0, end-a.SentAt) * a.Quote.HourlyFen
	}
	return (total + 3599) / 3600
}

func (j *Job) hasTime(now, work int64) bool {
	if now+work > j.Deadline-60 {
		return false
	}
	through := now + work + cleanupSeconds
	projected := j.estimate(through)
	// estimate only accrues charges for dispatched instances. Include the
	// proposed lease if we are still deciding whether to send it.
	if a := j.last(); a.SentAt == 0 || a.ReleasedAt != 0 {
		projected += ((through-now)*maxRate + 3599) / 3600
	}
	return projected <= j.ReservedFen
}

// Open reservations count once even across UTC day/month boundaries.
// Closed jobs are charged to the UTC period of their last event.
func (w *world) budget(j *Job) bool {
	date := time.Unix(w.Now, 0).UTC()
	day := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC).Unix()
	month := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC).Unix()
	var daily, monthly int64
	for _, other := range w.Jobs {
		if other == j {
			continue
		}
		at := other.Events[len(other.Events)-1].At
		amount := max(other.ReservedFen, other.CostFen)
		if other.ReservedFen > 0 || at >= day {
			daily += amount
		}
		if other.ReservedFen > 0 || at >= month {
			monthly += amount
		}
	}
	return maxHold <= j.BudgetFen && daily+maxHold <= dayLimit && monthly+maxHold <= monthLimit
}

func (w *world) slot(j *Job) error {
	for _, other := range w.Jobs {
		if other.Frozen {
			return ErrFrozen
		}
		if other != j && other.ReservedFen > 0 {
			return ErrBusy
		}
	}
	// Check independent inventory even after restarting with no known binding.
	for _, vm := range w.Fleet {
		if vm.Status != "terminated" {
			return ErrBusy
		}
	}
	return nil
}

// stop is used only when there is no outstanding simulated resource.
func (w *world) stop(j *Job, reason string) {
	j.Result = "blocked"
	j.Reason = reason
	j.ReservedFen = 0
	j.mark(w.Now, blocked, reason)
}

func (w *world) prepare(j *Job) error {
	if err := w.slot(j); err != nil {
		return err
	}
	if len(j.Attempts) > 0 {
		if !j.AllowRecovery || len(j.Attempts) >= 2 || j.last().ReleasedAt == 0 ||
			len(j.Checkpoints) != 2 || !j.validCheckpoints() {
			w.stop(j, "recovery_denied")
			return nil
		}
		if !j.hasTime(w.Now, bootSeconds+inputSeconds) {
			w.stop(j, "deadline")
			return nil
		}
		j.mark(w.Now, recovering, "resume_verified")
	}
	if !w.budget(j) {
		w.stop(j, "over_budget")
		return nil
	}
	for i, o := range w.Offers {
		if i > 0 || w.Now >= j.Quote.ExpiresAt || len(j.Attempts) > 0 {
			j.Quote = o.quote(w.Now)
			j.mark(w.Now, j.State, "requote")
		}
		if !j.Quote.valid(w.Now) || j.Quote.Zone != o.Zone || j.Quote.HourlyFen != o.HourlyFen {
			w.stop(j, "invalid_quote")
			return nil
		}
		if !o.InStock {
			j.mark(w.Now, j.State, "out_of_stock")
			continue // only an explicit stock refusal permits another zone
		}
		j.mark(w.Now, j.State, "preflight_passed")
		if j.Deadline == 0 {
			j.Deadline = w.Now + lifetime
		}
		j.ReservedFen = maxHold
		n := len(j.Attempts) + 1
		j.Attempts = append(j.Attempts, Attempt{
			Number: n, IntentID: fmt.Sprintf("sim-%s-%d", j.RequestID, n),
			Quote: j.Quote, Deadline: j.Deadline,
		})
		j.Released = false
		j.ReleaseStatus = "not_created"
		j.mark(w.Now, starting, "intent_saved")
		return nil
	}
	w.stop(j, "stock_exhausted")
	return nil
}

func (w *world) start(j *Job) {
	a := j.last()
	if a.SentAt != 0 {
		if a.InstanceID == "" {
			w.claim(j)
			return
		}
		vm := w.match(j)
		if vm == nil || vm.Status != "active" {
			w.freeze(j, "startup_unconfirmed")
			return
		}
		if w.Now-a.SentAt >= 180 || !j.hasTime(w.Now, bootSeconds) {
			j.Result = "failed"
			j.Reason = "startup_timeout"
			w.release(j)
			return
		}
		w.Now += bootSeconds
		j.mark(w.Now, running, "executor_ready")
		return
	}

	// A preflight is not a stock lock. Never change the saved request to
	// another zone or price between committing its intent and sending it.
	if !a.Quote.valid(w.Now) || a.Quote != j.Quote {
		w.stop(j, "invalid_quote")
		return
	}
	if !j.hasTime(w.Now, bootSeconds+int64(inputs-len(j.Checkpoints))*inputSeconds) {
		w.stop(j, "deadline")
		return
	}
	for _, o := range w.Offers {
		if o.Zone != a.Quote.Zone {
			continue
		}
		if o.HourlyFen != a.Quote.HourlyFen {
			w.stop(j, "invalid_quote")
			return
		}
		if !o.InStock {
			w.stop(j, "stock_exhausted")
			return
		}
		w.create(j)
		return
	}
	w.stop(j, "invalid_quote")
}
