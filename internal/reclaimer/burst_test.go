package reclaimer

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// Replay a burst of overlapping patrols against one immutable mixed inventory.
func TestBurst(t *testing.T) {
	const groups, patrols = 1024, 64
	s := fixture(t)
	template, vm := s.Leases[0], s.Inventory[0]
	s.Leases = nil
	s.Inventory = nil
	for n := 0; n < 8*groups; n++ {
		l, v := template, vm
		v.ID = "vm-" + strconv.Itoa(n)
		v.Tags.Attempt = "try-" + strconv.Itoa(n)
		l.InstanceID, l.Attempt = v.ID, v.Tags.Attempt
		switch n % 8 {
		case 0: // expired
		case 1:
			l.ExpiresAt++
		case 2:
			l.Return = LostReply
		case 3:
			v.State = "RELEASED"
		case 4:
			v.Tags.Project = "foreign"
			l.Scope.Project = "foreign"
		case 5:
			v.Tags.Deployment = ""
		case 6:
			l.InstanceID = "" // unique match after lost creation reply
		case 7:
			v.State = "TERMINATING"
		}
		s.Leases = append(s.Leases, l)
		s.Inventory = append(s.Inventory, v)
	}
	beforeLeases, beforeInventory := slices.Clone(s.Leases), slices.Clone(s.Inventory)
	i := New(s.Role.Scope)
	results := make(chan Plan, patrols)
	start := make(chan struct{})
	for range patrols {
		go func() {
			<-start
			results <- i.Inspect(s)
		}()
	}
	close(start)
	var first Plan
	replays := 0
	for range patrols {
		p := <-results
		if p.Replay {
			replays++
			if len(p.Records) != 0 || !p.FreezePurchases {
				t.Fatal("bad replay")
			}
		} else {
			first = p
		}
	}
	if replays != patrols-1 {
		t.Fatalf("got %d replays", replays)
	}
	if !slices.Equal(s.Leases, beforeLeases) || !slices.Equal(s.Inventory, beforeInventory) {
		t.Fatal("inspection mutated the caller's snapshot")
	}
	counts := map[Decision]int{}
	seen := make(map[string]bool)
	for _, r := range first.Records {
		n, err := strconv.Atoi(r.Attempt[len("try-"):])
		if err != nil || n%8 == 4 || seen[r.Attempt] {
			t.Fatalf("foreign or duplicate record: %+v", r)
		}
		seen[r.Attempt] = true
		if r.Decision == SuggestReturn && (n%8 != 0 && n%8 != 6 || r.InstanceID != "vm-"+strconv.Itoa(n)) {
			t.Fatalf("unsafe suggestion: %+v", r)
		}
		counts[r.Decision]++
	}
	want := map[Decision]int{SuggestReturn: 2 * groups, Wait: groups, Verify: 2 * groups, Released: groups, Alert: groups}
	if !reflect.DeepEqual(counts, want) {
		t.Fatalf("got %v, want %v", counts, want)
	}
	slices.Reverse(s.Leases)
	slices.Reverse(s.Inventory)
	if other := New(s.Role.Scope).Inspect(s); !reflect.DeepEqual(first, other) {
		t.Fatal("inventory order changed plan")
	}
	advance(&s)
	next := i.Inspect(s)
	if len(next.Records) != 7*groups {
		t.Fatalf("lost records on follow-up: %d", len(next.Records))
	}
	newlyExpired := 0
	for _, r := range next.Records {
		if r.Decision == SuggestReturn {
			n, err := strconv.Atoi(r.Attempt[len("try-"):])
			if err != nil || n%8 != 1 {
				t.Fatalf("repeated or unsafe suggestion: %+v", r)
			}
			newlyExpired++
		}
	}
	if newlyExpired != groups {
		t.Fatalf("want %d newly expired, got %d", groups, newlyExpired)
	}
	advance(&s)
	for _, r := range i.Inspect(s).Records {
		if r.Decision == SuggestReturn {
			t.Fatalf("repeated suggestion: %+v", r)
		}
	}
	t.Logf("inventory=%d patrols=%d replays=%d records=%d decisions=%v newly_expired=%d repeated_suggestions=0", len(s.Inventory), patrols, replays, len(first.Records), counts, newlyExpired)
}
