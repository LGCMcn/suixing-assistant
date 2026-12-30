package reclaimer

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func fixture(t *testing.T) Snapshot {
	t.Helper()
	data, err := os.ReadFile("testdata/expired.json")
	if err != nil {
		t.Fatal(err)
	}
	var s Snapshot
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func advance(s *Snapshot) {
	s.ObservedAt += 60
	s.Now = s.ObservedAt
	s.LastPatrolAt = s.Now - 60
}

func check(t *testing.T, p Plan, d Decision, reason string) {
	t.Helper()
	if !p.Simulated || p.Replay || len(p.Records) != 1 ||
		p.Records[0].Decision != d || p.Records[0].Reason != reason {
		t.Fatalf("want %s/%s, got %+v", d, reason, p)
	}
	if (d == Alert || d == Verify || d == SuggestReturn) && !p.FreezePurchases {
		t.Fatalf("unresolved resource did not hold purchases: %+v", p)
	}
}

func TestJSONPlan(t *testing.T) {
	s := fixture(t)
	raw, err := os.ReadFile("testdata/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(New(s.Role.Scope).Inspect(s), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, bytes.TrimSpace(raw)) {
		t.Fatalf("example plan differs:\n%s", got)
	}
}

func TestDecisionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*Snapshot)
		decision Decision
		reason   string
	}{
		{"deadline reached", func(*Snapshot) {}, SuggestReturn, "lease_expired"},
		{"active", func(s *Snapshot) { s.Leases[0].ExpiresAt++ }, Wait, "lease_active"},
		{"active no heartbeat", func(s *Snapshot) { s.Leases[0].ExpiresAt++; s.Inventory[0].HeartbeatAt = 0 }, Verify, "heartbeat_unconfirmed"},
		{"30s silence", func(s *Snapshot) { s.Leases[0].ExpiresAt++; s.Inventory[0].HeartbeatAt = s.Now - 30 }, Verify, "heartbeat_unconfirmed"},
		{"29s silence", func(s *Snapshot) { s.Leases[0].ExpiresAt++; s.Inventory[0].HeartbeatAt = s.Now - 29 }, Wait, "lease_active"},
		{"future heartbeat", func(s *Snapshot) { s.Leases[0].ExpiresAt++; s.Inventory[0].HeartbeatAt = s.Now + 1 }, Verify, "heartbeat_unconfirmed"},
		{"expired no heartbeat", func(s *Snapshot) { s.Inventory[0].HeartbeatAt = 0 }, SuggestReturn, "lease_expired"},
		{"one clock late", func(s *Snapshot) { s.Now-- }, Verify, "deadline_uncertain"},
		{"one clock early", func(s *Snapshot) { s.ObservedAt -= 30 }, Verify, "deadline_uncertain"},
		{"within skew", func(s *Snapshot) { s.Now += 30 }, SuggestReturn, "lease_expired"},
		{"stopped", func(s *Snapshot) { s.Inventory[0].State = "STOPPED"; s.Leases[0].ExpiresAt++ }, Verify, "nonterminal"},
		{"shutdown", func(s *Snapshot) { s.Inventory[0].State = "SHUTDOWN" }, SuggestReturn, "lease_expired"},
		{"terminating", func(s *Snapshot) { s.Inventory[0].State = "TERMINATING" }, Verify, "terminating"},
		{"terminal", func(s *Snapshot) { s.Inventory[0].State = "RELEASED" }, Released, "terminal_confirmed"},
		{"unsupported", func(s *Snapshot) { s.Inventory[0].State = "UNKNOWN" }, Alert, "unknown_state"},
		{"pending", func(s *Snapshot) { s.Leases[0].Return = Pending }, Verify, "return_pending"},
		{"lost reply", func(s *Snapshot) { s.Leases[0].Return = LostReply }, Verify, "return_unconfirmed"},
		{"failed", func(s *Snapshot) { s.Leases[0].Return = Failed }, Alert, "return_failed"},
		{"unrecognized receipt", func(s *Snapshot) { s.Leases[0].Return = "success" }, Alert, "unknown_return"},
		{"return denied", func(s *Snapshot) { s.Role.CanReturn = false }, Alert, "return_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			tc.change(&s)
			p := New(s.Role.Scope).Inspect(s)
			check(t, p, tc.decision, tc.reason)
			if (tc.decision == Wait || tc.decision == Released) && p.FreezePurchases {
				t.Fatalf("unexpected hold: %+v", p)
			}
		})
	}
}

func TestBlockedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Snapshot)
		reason string
	}{
		{"missing simulation flag", func(s *Snapshot) { s.Simulated = false }, "simulation_required"},
		{"foreign role", func(s *Snapshot) { s.Role.Scope.Project = "other" }, "scope_denied"},
		{"wrong network", func(s *Snapshot) { s.Role.Scope.Network = "other" }, "scope_denied"},
		{"no list", func(s *Snapshot) { s.Role.CanList = false }, "inspection_denied"},
		{"no leases", func(s *Snapshot) { s.Role.CanReadLeases = false }, "inspection_denied"},
		{"no records", func(s *Snapshot) { s.Role.CanRecord = false }, "inspection_denied"},
		{"no timestamp", func(s *Snapshot) { s.ObservedAt = 0 }, "clock_skew"},
		{"clock ahead", func(s *Snapshot) { s.Now += 31 }, "clock_skew"},
		{"clock behind", func(s *Snapshot) { s.Now -= 31 }, "clock_skew"},
		{"milliseconds", func(s *Snapshot) { s.Now *= 1000; s.ObservedAt *= 1000 }, "clock_skew"},
		{"partial", func(s *Snapshot) { s.Complete = false }, "incomplete_snapshot"},
		{"omitted inventory", func(s *Snapshot) { s.Inventory = nil }, "incomplete_snapshot"},
		{"omitted leases", func(s *Snapshot) { s.Leases = nil }, "incomplete_snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			i := New(s.Role.Scope)
			tc.change(&s)
			p := i.Inspect(s)
			if !p.FreezePurchases || !slices.Contains(p.Alerts, tc.reason) || len(p.Records) != 0 {
				t.Fatalf("want block %s, got %+v", tc.reason, p)
			}
		})
	}
	s := fixture(t)
	s.Role.Scope.Account = "*"
	p := New(s.Role.Scope).Inspect(s)
	if !slices.Contains(p.Alerts, "scope_denied") {
		t.Fatalf("wildcard accepted: %+v", p)
	}
}

func TestHoldDoesNotPreventCleanup(t *testing.T) {
	for _, age := range []int64{-1, 359, 360, 361, 1798588800} {
		s := fixture(t)
		s.LastPatrolAt = s.Now - age
		p := New(s.Role.Scope).Inspect(s)
		check(t, p, SuggestReturn, "lease_expired")
		if slices.Contains(p.Alerts, "patrol_unhealthy") != (age < 0 || age >= 360) {
			t.Fatalf("wrong patrol alert at age %d: %+v", age, p)
		}
	}
	s := fixture(t)
	s.LastPatrolAt = 0
	s.Leases[0].ExpiresAt++
	p := New(s.Role.Scope).Inspect(s)
	check(t, p, Wait, "lease_active")
	if !p.FreezePurchases {
		t.Fatal("patrol outage must freeze new purchases")
	}

	s = fixture(t)
	s.Role.CanReturn = false
	i := New(s.Role.Scope)
	check(t, i.Inspect(s), Alert, "return_denied")
	advance(&s)
	s.Role.CanReturn = true
	check(t, i.Inspect(s), SuggestReturn, "lease_expired")
	advance(&s)
	s.Role.CanReturn = false
	s.Inventory[0].State = "RELEASED"
	p = i.Inspect(s)
	check(t, p, Released, "terminal_confirmed")
	if !p.FreezePurchases {
		t.Fatal("missing return permission was silently ignored")
	}
}
