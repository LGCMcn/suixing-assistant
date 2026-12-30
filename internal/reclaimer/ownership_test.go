package reclaimer

import (
	"slices"
	"testing"
)

func TestOwnershipMustBeUniqueAndExact(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Snapshot)
		reason string
	}{
		{"missing lease", func(s *Snapshot) { s.Leases = []Lease{} }, "unknown_owner"},
		{"missing scope", func(s *Snapshot) { s.Leases[0].Scope.Project = "" }, "invalid_lease"},
		{"missing image", func(s *Snapshot) { s.Leases[0].Image = "" }, "invalid_lease"},
		{"invalid window", func(s *Snapshot) { s.Leases[0].CreateFrom = s.Now }, "invalid_lease"},
		{"wrong binding", func(s *Snapshot) { s.Leases[0].InstanceID = "vm-2" }, "ownership_mismatch"},
		{"different account", func(s *Snapshot) { s.Inventory[0].Account = "foreign" }, "binding_mismatch"},
		{"different region", func(s *Snapshot) { s.Inventory[0].Region = "foreign" }, "binding_mismatch"},
		{"different network", func(s *Snapshot) { s.Inventory[0].Network = "foreign" }, "binding_mismatch"},
		{"different project", func(s *Snapshot) { s.Inventory[0].Tags.Project = "foreign" }, "binding_mismatch"},
		{"different deployment", func(s *Snapshot) { s.Inventory[0].Tags.Deployment = "foreign" }, "binding_mismatch"},
		{"different attempt", func(s *Snapshot) { s.Inventory[0].Tags.Attempt = "try-2" }, "binding_mismatch"},
		{"no project tag", func(s *Snapshot) { s.Inventory[0].Tags.Project = "" }, "ownership_mismatch"},
		{"no attempt tag", func(s *Snapshot) { s.Inventory[0].Tags.Attempt = "" }, "unknown_owner"},
		{"not spot", func(s *Snapshot) { s.Inventory[0].ChargeType = "PREPAID" }, "ownership_mismatch"},
		{"wrong image", func(s *Snapshot) { s.Inventory[0].Image = "other" }, "ownership_mismatch"},
		{"created before", func(s *Snapshot) { s.Inventory[0].CreatedAt = s.Leases[0].CreateFrom - 1 }, "ownership_mismatch"},
		{"created after", func(s *Snapshot) { s.Inventory[0].CreatedAt = s.Leases[0].CreateUntil + 1 }, "ownership_mismatch"},
		{"duplicate lease", func(s *Snapshot) { s.Leases = append(s.Leases, s.Leases[0]) }, "duplicate_lease"},
		{"duplicate ID", func(s *Snapshot) {
			v := s.Inventory[0]
			v.Tags.Project = "foreign"
			s.Inventory = append(s.Inventory, v)
		}, "ownership_mismatch"},
		{"two candidates", func(s *Snapshot) {
			s.Leases[0].InstanceID = ""
			v := s.Inventory[0]
			v.ID = "vm-2"
			s.Inventory = append(s.Inventory, v)
		}, "ambiguous_owner"},
		{"two attempts claim one ID", func(s *Snapshot) {
			l := s.Leases[0]
			l.Attempt = "try-2"
			s.Leases = append(s.Leases, l)
		}, "binding_conflict"},
		{"unbound claims reserved ID", func(s *Snapshot) {
			l := s.Leases[0]
			s.Leases[0].InstanceID = ""
			l.Attempt = "try-2"
			s.Leases = append(s.Leases, l)
		}, "binding_conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			i := New(s.Role.Scope)
			tc.change(&s)
			// Even a purported terminal state cannot override an ownership error.
			for _, state := range []string{"RUNNING", "RELEASED"} {
				s.Inventory[0].State = state
				p := i.Inspect(s)
				if !p.FreezePurchases || !slices.Contains(p.Alerts, tc.reason) {
					t.Fatalf("want alert %s, got %+v", tc.reason, p)
				}
				for _, r := range p.Records {
					if r.Decision != Alert {
						t.Fatalf("unsafe decision: %+v", r)
					}
				}
				advance(&s)
			}
		})
	}
}

func TestForeignProjectDoesNotEnterPlan(t *testing.T) {
	s := fixture(t)
	scope := s.Role.Scope
	s.Inventory[0].Tags.Project = "foreign"
	s.Leases[0].Scope.Project = "foreign"
	p := New(scope).Inspect(s)
	if len(p.Records) != 0 || len(p.Alerts) != 0 || p.FreezePurchases {
		t.Fatalf("foreign project affected inspection: %+v", p)
	}
}

func TestMissingLeaseAlsoReportsUnownedInventory(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	check(t, i.Inspect(s), SuggestReturn, "lease_expired")
	advance(&s)
	s.Leases = []Lease{}
	another := s.Inventory[0]
	another.ID = "vm-2"
	s.Inventory = append(s.Inventory, another)
	p := i.Inspect(s)
	if len(p.Records) != 3 || p.Records[0].Reason != "lease_missing" ||
		p.Records[1].Reason != "unknown_owner" || p.Records[2].InstanceID != "vm-2" {
		t.Fatalf("incomplete or unstable alert order: %+v", p)
	}
}

func TestLostCreationReplyKeepsBinding(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	s.Leases[0].InstanceID = ""
	s.Leases[0].ExpiresAt += 60
	check(t, i.Inspect(s), Wait, "lease_active")
	advance(&s)
	p := i.Inspect(s)
	check(t, p, SuggestReturn, "lease_expired")
	if p.Records[0].InstanceID != "vm-1" {
		t.Fatalf("unique binding missing: %+v", p)
	}
	advance(&s)
	s.Inventory[0].ID = "vm-2"
	check(t, i.Inspect(s), Alert, "ownership_mismatch")
	advance(&s)
	s.Leases[0].InstanceID = "vm-2"
	check(t, i.Inspect(s), Alert, "lease_changed")
	advance(&s)
	s.Inventory[0].ID = "vm-1"
	s.Leases[0].InstanceID = "vm-1"
	s.Leases[0].ExpiresAt++
	check(t, i.Inspect(s), Alert, "lease_changed")
}

func TestLeaseDisappearanceAndIDReuse(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	check(t, i.Inspect(s), SuggestReturn, "lease_expired")
	advance(&s)
	old := s.Leases[0]
	v := s.Inventory[0]
	s.Inventory = []Instance{}
	s.Leases = []Lease{}
	check(t, i.Inspect(s), Alert, "lease_missing")
	advance(&s)
	old.Attempt = "try-2"
	v.Tags.Attempt = old.Attempt
	s.Leases = []Lease{old}
	s.Inventory = []Instance{v}
	p := i.Inspect(s)
	if !slices.Contains(p.Alerts, "binding_conflict") || !slices.Contains(p.Alerts, "lease_missing") {
		t.Fatalf("instance rebound across attempts: %+v", p)
	}
}
