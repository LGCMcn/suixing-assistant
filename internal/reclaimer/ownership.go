package reclaimer

import "strings"

func present(v string) bool {
	return v != "" && v != "*" && strings.TrimSpace(v) == v
}

func (s Scope) valid() bool {
	return present(s.Account) && present(s.Region) && present(s.Network) &&
		present(s.Project) && present(s.Deployment)
}

// Known foreign resources are ignored. A missing label inside the boundary
// is ambiguous and must be reported rather than treated as a match.
func (s Scope) foreign(other Scope) bool {
	return other.Account != "" && other.Account != s.Account ||
		other.Region != "" && other.Region != s.Region ||
		other.Network != "" && other.Network != s.Network ||
		other.Project != "" && other.Project != s.Project ||
		other.Deployment != "" && other.Deployment != s.Deployment
}

func (v Instance) scope() Scope {
	return Scope{v.Account, v.Region, v.Network, v.Tags.Project, v.Tags.Deployment}
}

func (l Lease) valid(scope Scope) bool {
	return l.Scope == scope && present(l.Attempt) && present(l.Image) &&
		(l.InstanceID == "" || present(l.InstanceID)) &&
		l.CreateFrom > 0 && l.CreateFrom <= l.CreateUntil && l.CreateUntil < l.ExpiresAt &&
		l.ExpiresAt <= lastUnixSecond
}

func (v Instance) matches(l Lease, observedAt int64) bool {
	return present(v.ID) && v.scope() == l.Scope && v.Tags.Attempt == l.Attempt &&
		(l.InstanceID == "" || v.ID == l.InstanceID) &&
		v.ChargeType == "SPOTPAID" && v.Image == l.Image &&
		v.CreatedAt >= l.CreateFrom && v.CreatedAt <= l.CreateUntil && v.CreatedAt <= observedAt
}

// Count IDs even for out-of-scope inventory. A tag change on a known ID
// must never turn that instance into evidence of absence.
type inventoryIndex struct {
	leases              []Lease
	leaseCount, idCount map[string]int
	claims              map[string]string
	candidates          map[string][]Instance
}

func (i *Inspector) index(s Snapshot, p *Plan) inventoryIndex {
	x := inventoryIndex{
		leaseCount: make(map[string]int), idCount: make(map[string]int),
		claims: make(map[string]string), candidates: make(map[string][]Instance),
	}
	for _, l := range s.Leases {
		if l.InstanceID != "" {
			_, taken := x.claims[l.InstanceID]
			if taken || i.scope.foreign(l.Scope) || !present(l.Attempt) {
				x.claims[l.InstanceID] = "" // reserved, no valid claimant
			} else {
				x.claims[l.InstanceID] = l.Attempt
			}
		}
		if i.scope.foreign(l.Scope) {
			continue
		}
		x.leaseCount[l.Attempt]++
		if x.leaseCount[l.Attempt] == 1 {
			x.leases = append(x.leases, l)
		}
	}
	for _, v := range s.Inventory {
		x.idCount[v.ID]++
		if i.scope.foreign(v.scope()) {
			continue
		}
		key := v.Tags.Attempt
		if !present(key) || x.leaseCount[key] == 0 {
			p.add(Record{key, v.ID, Alert, "blocked", "unknown_owner"})
			continue
		}
		x.candidates[key] = append(x.candidates[key], v)
	}
	return x
}

func (i *Inspector) conflict(x inventoryIndex, id, key string) bool {
	claim, reserved := x.claims[id]
	owner, bound := i.owners[id]
	return reserved && claim != key || bound && owner != key
}
