package spot

import "errors"

// machine is provider-side inventory, not the scheduler's binding. Only the
// fixed demo deployment exists. No external provider can be configured.
type machine struct {
	ID           string
	Owner        string
	IntentID     string
	Attempt      int
	Quote        Quote
	CreatedAt    int64
	Deadline     int64
	Status       string
	DenyRelease  bool
	TerminatesAt int64
}

func (vm *machine) poll(now int64) string {
	if vm.Status == "terminating" && vm.TerminatesAt > 0 && vm.TerminatesAt <= now {
		vm.Status = "terminated"
	}
	return vm.Status
}

func (w *world) create(j *Job) {
	a := j.last()
	a.SentAt = w.Now
	vm := machine{
		ID: "vm-" + a.IntentID, Owner: j.RequestID, IntentID: a.IntentID, Attempt: a.Number,
		Quote: a.Quote, CreatedAt: w.Now, Deadline: a.Deadline, Status: "active",
		DenyRelease: j.Scenario == "cleanup-failed",
	}
	w.Fleet = append(w.Fleet, vm)
	if j.Scenario == "lost-reply" {
		j.ReleaseStatus = "unknown"
		j.mark(w.Now, recovering, "reply_lost")
		return
	}
	a.InstanceID = vm.ID
	j.ReleaseStatus = "active"
	j.mark(w.Now, starting, "instance_bound")
}

// A missing, ambiguous or inconsistent match never authorizes a new purchase
// or a termination. Verify the lease even if the caller already knows an ID.
func (w *world) match(j *Job) *machine {
	a := j.last()
	var found *machine
	for i := range w.Fleet {
		vm := &w.Fleet[i]
		if vm.IntentID != a.IntentID {
			continue
		}
		if found != nil || vm.Owner != j.RequestID || vm.Attempt != a.Number ||
			vm.Quote != a.Quote || vm.CreatedAt != a.SentAt || vm.Deadline != a.Deadline ||
			vm.ID == "" || (a.InstanceID != "" && vm.ID != a.InstanceID) {
			return nil
		}
		found = vm
	}
	return found
}

func (w *world) claim(j *Job) {
	vm := w.match(j)
	if vm == nil || vm.Status != "active" {
		w.freeze(j, "claim_unconfirmed")
		return
	}
	j.last().InstanceID = vm.ID
	j.ReleaseStatus = "active"
	j.mark(w.Now, starting, "instance_claimed")
}

func (w *world) freeze(j *Job, reason string) {
	if j.Result == pending {
		j.Result = "failed"
	}
	j.Frozen = true
	j.ReleaseStatus = cleanupFailed
	j.mark(w.Now, cleanupFailed, reason)
}

func (w *world) release(j *Job) {
	if len(j.Attempts) == 0 || j.last().SentAt == 0 || j.last().ReleasedAt != 0 {
		j.ReservedFen = 0
		j.mark(w.Now, blocked, "no_active_instance")
		return
	}
	vm := w.match(j)
	if vm == nil {
		w.freeze(j, "release_unconfirmed")
		return
	}
	// Cancellation can race a lost response, even if the provider already
	// terminated the instance before we could bind it.
	if a := j.last(); a.InstanceID == "" {
		a.InstanceID = vm.ID
		j.mark(w.Now, releasing, "instance_claimed")
	}
	if vm.Status == "terminated" {
		j.mark(w.Now, releasing, "release_detected")
		return
	}
	j.mark(w.Now, releasing, "release_requested")
	if vm.DenyRelease {
		w.freeze(j, "release_denied")
		return
	}
	vm.Status = "terminating"
	vm.TerminatesAt = w.Now + cleanupSeconds
	j.ReleaseStatus = "terminating"
}

// verifyRelease is a separate transaction from release. Only the simulator's
// explicit terminal observation frees the slot, not the request or a timeout.
func (w *world) verifyRelease(j *Job) {
	vm := w.match(j)
	if vm == nil {
		w.freeze(j, "release_unconfirmed")
		return
	}
	w.Now += cleanupSeconds
	if vm.poll(w.Now) != "terminated" {
		w.freeze(j, "release_unconfirmed")
		return
	}
	j.last().ReleasedAt = w.Now
	j.Released = true
	j.Frozen = false
	j.ReleaseStatus = released
	j.mark(w.Now, released, "release_verified")
	if j.Result == pending {
		// Preemption keeps the original hold and deadline for the next attempt.
		j.mark(w.Now, recovering, "resume_pending")
	} else {
		j.ReservedFen = 0
	}
}

// RetryCleanup simulates restored release permission. A subsequent Step must
// still verify termination before the freeze can be lifted.
func (l *Ledger) RetryCleanup(id string) (Job, error) {
	return l.changeJob(id, func(w *world, j *Job) error {
		if j.State != cleanupFailed {
			return errors.New("spot: cleanup has not failed")
		}
		if vm := w.match(j); vm != nil {
			vm.DenyRelease = false
		}
		w.release(j)
		return nil
	})
}
