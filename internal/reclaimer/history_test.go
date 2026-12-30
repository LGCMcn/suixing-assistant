package reclaimer

import (
	"slices"
	"testing"
)

func TestReplayAndLostReturnReply(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	check(t, i.Inspect(s), SuggestReturn, "lease_expired")
	for range 3 {
		p := i.Inspect(s)
		if !p.Replay || len(p.Records) != 0 || !p.FreezePurchases {
			t.Fatalf("duplicate plan: %+v", p)
		}
	}
	advance(&s)
	check(t, i.Inspect(s), Verify, "already_suggested")
	advance(&s)
	s.Leases[0].Return = LostReply
	p := i.Inspect(s)
	check(t, p, Verify, "return_unconfirmed")
	if !slices.Contains(p.Alerts, "return_unconfirmed") || p.Records[0].Status != "cleanup_failed" {
		t.Fatalf("lost confirmation did not alert: %+v", p)
	}
	advance(&s)
	s.Leases[0].Return = ""
	check(t, i.Inspect(s), Verify, "return_unconfirmed")
	advance(&s)
	s.Inventory[0].State = "TERMINATING"
	check(t, i.Inspect(s), Verify, "terminating")
	advance(&s)
	s.Inventory[0].State = "RELEASED"
	p = i.Inspect(s)
	check(t, p, Released, "terminal_confirmed")
	if p.FreezePurchases {
		t.Fatal("confirmation did not clear return hold")
	}
	advance(&s)
	s.Inventory[0].State = "RUNNING"
	check(t, i.Inspect(s), Alert, "reappeared")
	advance(&s)
	check(t, i.Inspect(s), Alert, "reappeared")
	advance(&s)
	s.Inventory = []Instance{}
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
	advance(&s)
	check(t, i.Inspect(s), Released, "absence_confirmed")
}

func TestTagChangeCannotReuseTerminalEvidence(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	s.Inventory[0].State = "RELEASED"
	check(t, i.Inspect(s), Released, "terminal_confirmed")
	advance(&s)
	s.Inventory[0].Tags.Project = "other"
	s.Inventory[0].State = "RUNNING"
	check(t, i.Inspect(s), Alert, "binding_mismatch")
	advance(&s)
	s.Inventory = []Instance{}
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
}

func TestReplayCannotLiftAFreeze(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	s.Inventory[0].State = "RELEASED"
	check(t, i.Inspect(s), Released, "terminal_confirmed")
	s.Complete = false
	if p := i.Inspect(s); !p.FreezePurchases {
		t.Fatal("incomplete snapshot missed")
	}
	s.Complete = true
	if p := i.Inspect(s); !p.Replay || !p.FreezePurchases {
		t.Fatalf("replay cleared a hold: %+v", p)
	}
	advance(&s)
	s.Inventory = []Instance{}
	check(t, i.Inspect(s), Released, "terminal_confirmed")
}

func TestAbsenceRequiresFreshCompleteEvidence(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	v := s.Inventory[0]
	s.Leases[0].Return = LostReply
	s.Inventory = []Instance{}
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
	if p := i.Inspect(s); !p.Replay || len(p.Records) != 0 {
		t.Fatalf("duplicate evidence: %+v", p)
	}
	advance(&s)
	s.Complete = false
	if p := i.Inspect(s); !p.FreezePurchases || len(p.Records) != 0 {
		t.Fatal(p)
	}
	advance(&s)
	s.Complete = true
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
	advance(&s)
	s.Role.CanList = false
	if p := i.Inspect(s); !p.FreezePurchases || len(p.Records) != 0 {
		t.Fatal(p)
	}
	advance(&s)
	s.Role.CanList = true
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
	advance(&s)
	s.Inventory = []Instance{v}
	check(t, i.Inspect(s), Verify, "return_unconfirmed")
	advance(&s)
	s.Inventory = []Instance{}
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
	previous := s
	advance(&s)
	p := i.Inspect(s)
	check(t, p, Released, "absence_confirmed")
	if p.FreezePurchases {
		t.Fatal("two complete misses must clear the hold")
	}
	if p := i.Inspect(previous); !slices.Contains(p.Alerts, "stale_snapshot") || len(p.Records) != 0 {
		t.Fatalf("stale evidence accepted: %+v", p)
	}
}

func TestNoNegativeProofBeforeWindowClosesOrWithoutID(t *testing.T) {
	s := fixture(t)
	i := New(s.Role.Scope)
	s.Inventory = []Instance{}
	s.Now = s.Leases[0].CreateFrom
	s.ObservedAt = s.Now
	s.LastPatrolAt = s.Now
	for range 3 {
		check(t, i.Inspect(s), Verify, "absence_unconfirmed")
		advance(&s)
	}
	check(t, i.Inspect(s), Released, "absence_confirmed")
	s.Leases[0].InstanceID = ""
	i = New(s.Role.Scope)
	for range 4 {
		advance(&s)
		check(t, i.Inspect(s), Verify, "creation_unconfirmed")
	}
	s.Leases[0].InstanceID = "vm-1"
	advance(&s)
	check(t, i.Inspect(s), Verify, "absence_unconfirmed")
}
