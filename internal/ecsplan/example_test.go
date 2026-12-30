package ecsplan_test

import (
	"fmt"

	"personal.assistant/settings/internal/ecsplan"
)

// Every identifier and tariff in this snapshot is fictional.
func sample() (ecsplan.Request, ecsplan.Snapshot) {
	req := ecsplan.Request{
		RegionID: "demo-bay", SpotStrategy: ecsplan.SpotWithPriceLimit,
		MaxSpotHourlyFen: 39, DurationSeconds: 900, BudgetFen: 15,
		MinVCPU: 2, MinMemoryGiB: 4, SystemDiskGiB: 40, BandwidthMbps: 2,
	}
	offer := ecsplan.Offer{
		RegionID: "demo-bay", ZoneID: "demo-bay-a", InstanceType: "ecs.demo.small",
		InstanceChargeType: "PostPaid", SpotStrategy: ecsplan.SpotWithPriceLimit,
		ZoneStatus: "Available", InstanceStatus: "Available",
		VCPU: 2, MemoryGiB: 4, SystemDiskCategory: "demo-ssd",
		SystemDiskGiB: 40, BandwidthMbps: 2,
		InstanceHourlyFen: 39, DiskHourlyFen: 9, BandwidthHourlyFen: 5,
	}
	return req, ecsplan.Snapshot{CapturedAt: 1798588800, Offers: []ecsplan.Offer{offer}}
}

func ExampleEvaluate() {
	req, snap := sample()
	result := ecsplan.Evaluate(req, snap, 1798588810)
	if result.Status == "planned" {
		first := result.Candidates[0]
		fmt.Println(result.Simulated, result.Status, first.Offer.ZoneID, first.Cost.TotalFen, result.ExpiresAt)
	}

	req.BudgetFen = 14
	blocked := ecsplan.Evaluate(req, snap, 1798588810)
	fmt.Println(blocked.Simulated, blocked.Status, len(blocked.Candidates), blocked.Rejected[0].Code)
	// Output:
	// true planned demo-bay-a 15 1798588860
	// true blocked 0 over_budget
}
