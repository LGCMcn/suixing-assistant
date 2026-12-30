package reclaimer

import (
	"slices"
	"strings"
	"sync"
)

const (
	maxClockSkew     = 30
	heartbeatTimeout = 30
	patrolTimeout    = 6 * 60
	lastUnixSecond   = 253402300799 // end of year 9999, reject millisecond inputs
)

// Inspector keeps one simulation's history. Reuse it for successive snapshots
// of the same scope. Inspections are serialized, including concurrent replays.
type Inspector struct {
	mu         sync.Mutex
	scope      Scope
	lastAt     int64
	lastFreeze bool
	attempts   map[string]*attempt
	owners     map[string]string // instance ID -> attempt
	missing    map[string]bool   // bound attempts absent from the previous complete scan
}

type attempt struct {
	lease       Lease
	pending     bool
	confirmedBy string
	reappeared  bool
}

func New(scope Scope) *Inspector {
	return &Inspector{
		scope:    scope,
		attempts: make(map[string]*attempt),
		owners:   make(map[string]string),
	}
}

// Inspect returns a delta for a fresh inventory timestamp. An invalid or
// partial snapshot breaks consecutive absence evidence. It cannot clear a hold.
func (i *Inspector) Inspect(s Snapshot) Plan {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := Plan{Simulated: true, ObservedAt: s.ObservedAt, Alerts: []string{}, Records: []Record{}}
	if reason := i.invalid(s); reason != "" {
		i.missing = nil
		i.lastFreeze = true
		p.hold(reason)
		return p
	}

	if s.LastPatrolAt <= 0 || s.LastPatrolAt > s.Now || s.Now-s.LastPatrolAt >= patrolTimeout {
		p.hold("patrol_unhealthy")
	}
	if !s.Role.CanReturn {
		p.hold("return_denied")
	}
	if s.ObservedAt == i.lastAt {
		p.Replay = true
		p.FreezePurchases = p.FreezePurchases || i.lastFreeze
		i.lastFreeze = p.FreezePurchases
		return p
	}

	index := i.index(s, &p)
	for key, a := range i.attempts {
		// A known ID in inventory needs fresh proof, even if its tags now
		// conflict or its control record disappeared. Never reuse old proof.
		if a.confirmedBy != "" && index.idCount[a.lease.InstanceID] != 0 {
			a.confirmedBy, a.reappeared = "", true
		}
		if a.confirmedBy == "" && index.leaseCount[key] == 0 {
			p.add(Record{key, a.lease.InstanceID, Alert, "blocked", "lease_missing"})
		}
	}
	missing := make(map[string]bool)
	for _, l := range index.leases {
		r := i.review(s, index, l, missing)
		p.add(r)
		if r.Decision == Verify && min(s.Now, s.ObservedAt) >= l.ExpiresAt {
			p.hold("expired_unreleased")
		}
	}
	slices.SortFunc(p.Records, func(a, b Record) int {
		if c := strings.Compare(a.Attempt, b.Attempt); c != 0 {
			return c
		}
		if c := strings.Compare(a.InstanceID, b.InstanceID); c != 0 {
			return c
		}
		return strings.Compare(a.Reason, b.Reason)
	})
	slices.Sort(p.Alerts)
	p.Alerts = slices.Compact(p.Alerts)
	i.lastAt, i.lastFreeze, i.missing = s.ObservedAt, p.FreezePurchases, missing
	return p
}

func (i *Inspector) invalid(s Snapshot) string {
	switch {
	case !s.Simulated:
		return "simulation_required"
	case !i.scope.valid() || s.Role.Scope != i.scope:
		return "scope_denied"
	case !s.Role.CanList || !s.Role.CanReadLeases || !s.Role.CanRecord:
		return "inspection_denied"
	case s.Now <= 0 || s.Now > lastUnixSecond || s.ObservedAt <= 0 || s.ObservedAt > lastUnixSecond ||
		s.Now-s.ObservedAt > maxClockSkew || s.ObservedAt-s.Now > maxClockSkew:
		return "clock_skew"
	case s.ObservedAt < i.lastAt:
		return "stale_snapshot"
	case !s.Complete || s.Leases == nil || s.Inventory == nil:
		return "incomplete_snapshot"
	}
	return ""
}

func (p *Plan) hold(reason string) {
	p.FreezePurchases = true
	p.Alerts = append(p.Alerts, reason)
}

func (p *Plan) add(r Record) {
	p.Records = append(p.Records, r)
	switch r.Decision {
	case Alert:
		p.hold(r.Reason)
	case SuggestReturn:
		p.hold("expired_unreleased")
	case Verify:
		p.FreezePurchases = true
		if r.Status == "cleanup_failed" {
			p.hold(r.Reason)
		}
	}
}
