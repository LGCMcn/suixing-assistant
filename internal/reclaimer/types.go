// Package reclaimer plans offline checks of simulated spot instances.
// It never performs a resource operation or reads a clock or credential.
package reclaimer

// Scope is the exact project boundary chosen by the simulator.
type Scope struct {
	Account, Region, Network string
	Project, Deployment      string
}

type Role struct {
	Scope                                        Scope
	CanList, CanReadLeases, CanRecord, CanReturn bool
}

// Lease is one pre-recorded attempt. An empty InstanceID means the creation
// response was lost. Only a unique, fully matching instance may fill the gap.
type Lease struct {
	Scope                              Scope
	Attempt, InstanceID, Image         string
	CreateFrom, CreateUntil, ExpiresAt int64
	Return                             ReturnState
}

// ReturnState describes supplied evidence, never an instruction.
type ReturnState string

const (
	Pending   ReturnState = "pending"
	LostReply ReturnState = "lost-reply"
	Failed    ReturnState = "failed"
)

type Tags struct {
	Project, Deployment, Attempt string
}

type Instance struct {
	ID, Account, Region, Network string
	Tags                         Tags
	Image, ChargeType, State     string
	CreatedAt, HeartbeatAt       int64
}

// Snapshot represents a single inventory observation. All times are Unix
// seconds. Complete certifies full coverage of the role's scope and all pages.
type Snapshot struct {
	Simulated                     bool
	Now, ObservedAt, LastPatrolAt int64
	Role                          Role
	Complete                      bool
	Leases                        []Lease
	Inventory                     []Instance
}

type Decision string

const (
	Wait          Decision = "wait"
	Verify        Decision = "verify"
	SuggestReturn Decision = "suggest_return"
	Released      Decision = "released"
	Alert         Decision = "alert"
)

// Record concerns resource status only. It makes no assertion about task
// success or billing. No field contains a provider request.
type Record struct {
	Attempt, InstanceID string
	Decision            Decision
	Status, Reason      string
}

type Plan struct {
	Simulated       bool
	ObservedAt      int64
	Replay          bool
	FreezePurchases bool
	Alerts          []string
	Records         []Record
}
