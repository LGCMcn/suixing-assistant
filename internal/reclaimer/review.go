package reclaimer

// Resolve immutable ownership before inspecting status, time, or return evidence.
func (i *Inspector) review(s Snapshot, x inventoryIndex, l Lease, missing map[string]bool) Record {
	block := func(reason string) Record {
		return Record{l.Attempt, l.InstanceID, Alert, "blocked", reason}
	}
	if x.leaseCount[l.Attempt] != 1 {
		return Record{l.Attempt, "", Alert, "blocked", "duplicate_lease"}
	}
	if !l.valid(i.scope) {
		return block("invalid_lease")
	}
	a := i.attempts[l.Attempt]
	if a != nil {
		previous := a.lease
		if l.InstanceID == "" {
			l.InstanceID = previous.InstanceID
		}
		if previous.InstanceID == "" {
			previous.InstanceID = l.InstanceID
		}
		previous.Return = l.Return // the only mutable observation on a bound lease
		if l != previous {
			return block("lease_changed")
		}
	}

	candidates := x.candidates[l.Attempt]
	switch len(candidates) {
	case 0:
		if l.InstanceID != "" && x.idCount[l.InstanceID] != 0 {
			return block("binding_mismatch")
		}
	case 1:
		v := candidates[0]
		if x.idCount[v.ID] != 1 || !v.matches(l, s.ObservedAt) {
			return block("ownership_mismatch")
		}
		l.InstanceID = v.ID
	default:
		return block("ambiguous_owner")
	}
	if l.InstanceID != "" && i.conflict(x, l.InstanceID, l.Attempt) {
		return block("binding_conflict")
	}
	if a == nil {
		a = &attempt{lease: l}
		i.attempts[l.Attempt] = a
	}
	if l.InstanceID != "" {
		a.lease.InstanceID = l.InstanceID
		i.owners[l.InstanceID] = l.Attempt
	}
	if l.Return != "" {
		a.lease.Return = l.Return
	}
	if len(candidates) == 0 {
		return i.absence(a, s.ObservedAt, missing)
	}
	return a.decide(s, candidates[0])
}

func (i *Inspector) absence(a *attempt, at int64, missing map[string]bool) Record {
	l := a.lease
	if l.InstanceID == "" {
		return Record{l.Attempt, "", Verify, "recovering", "creation_unconfirmed"}
	}
	if a.confirmedBy == "" && at > l.CreateUntil {
		if i.missing[l.Attempt] {
			a.confirmedBy, a.reappeared = "absence_confirmed", false
		} else {
			missing[l.Attempt] = true
		}
	}
	if a.confirmedBy != "" {
		return Record{l.Attempt, l.InstanceID, Released, "released", a.confirmedBy}
	}
	return Record{l.Attempt, l.InstanceID, Verify, "recovering", "absence_unconfirmed"}
}

func (a *attempt) decide(s Snapshot, v Instance) Record {
	l := a.lease
	result := func(d Decision, status, reason string) Record {
		return Record{l.Attempt, v.ID, d, status, reason}
	}
	if v.State == "RELEASED" {
		a.confirmedBy, a.reappeared = "terminal_confirmed", false
		return result(Released, "released", a.confirmedBy)
	}
	if a.reappeared {
		return result(Alert, "blocked", "reappeared")
	}
	if v.State == "TERMINATING" {
		a.pending = true
		return result(Verify, "releasing", "terminating")
	}
	switch v.State {
	case "RUNNING", "STOPPED", "SHUTDOWN":
	default:
		return result(Alert, "blocked", "unknown_state")
	}
	switch l.Return {
	case LostReply:
		return result(Verify, "cleanup_failed", "return_unconfirmed")
	case Failed:
		return result(Alert, "cleanup_failed", "return_failed")
	case Pending:
		return result(Verify, "releasing", "return_pending")
	case "":
	default:
		return result(Alert, "blocked", "unknown_return")
	}
	if a.pending {
		return result(Verify, "releasing", "already_suggested")
	}
	// Both clocks must have crossed the deadline. A missing heartbeat alone
	// never shortens a lease, and a fresh heartbeat cannot extend one.
	if min(s.Now, s.ObservedAt) >= l.ExpiresAt {
		if !s.Role.CanReturn {
			return result(Alert, "cleanup_failed", "return_denied")
		}
		a.pending = true
		return result(SuggestReturn, "releasing", "lease_expired")
	}
	if max(s.Now, s.ObservedAt) >= l.ExpiresAt {
		return result(Verify, "recovering", "deadline_uncertain")
	}
	if v.State != "RUNNING" {
		return result(Verify, "recovering", "nonterminal")
	}
	if v.HeartbeatAt < v.CreatedAt || v.HeartbeatAt > s.ObservedAt ||
		s.ObservedAt-v.HeartbeatAt >= heartbeatTimeout {
		return result(Verify, "recovering", "heartbeat_unconfirmed")
	}
	return result(Wait, "running", "lease_active")
}
