package cvmplan_test

import (
	"fmt"

	"personal.assistant/settings/internal/cvmplan"
)

func ExampleSelect() {
	const now int64 = 1_800_000_000 // Fixed simulation clock.
	req := cvmplan.Request{
		Region: "ap-guangzhou", Zones: []string{"ap-guangzhou-3", "ap-guangzhou-4"},
		CPU: 2, MemoryGiB: 4, DiskType: "DEMO_SSD", DiskGiB: 20,
		BandwidthMbps: 2, DurationSeconds: 900, MaxCostFen: 13,
	}
	spot := cvmplan.Offer{
		Simulated: true, Region: req.Region, Zone: req.Zones[0],
		InstanceType: "DEMO.A", ChargeType: cvmplan.SpotPaid, Available: 2,
		CPU: 2, MemoryGiB: 4, DiskType: "DEMO_SSD", MinDiskGiB: 20, MaxDiskGiB: 100,
		MaxBandwidthMbps: 5, MaxDurationSeconds: 3600,
		QuotedAt: now, ExpiresAt: now + 60,
		Rates: cvmplan.Rates{ComputeFenPerHour: 24, DiskFenPerGiBHour: 1, BandwidthFenPerMbpsHour: 3},
	}
	regular, stale, costly := spot, spot, spot
	regular.ChargeType, regular.Rates.ComputeFenPerHour = "POSTPAID_BY_HOUR", 1
	stale.QuotedAt, stale.ExpiresAt = now-60, now
	costly.Zone, costly.Rates.ComputeFenPerHour = req.Zones[1], 28

	result, err := cvmplan.Select(req, []cvmplan.Offer{regular, stale, costly, spot}, now)
	if err != nil {
		fmt.Println(err)
		return
	}
	q := result.Ranked[0]
	fmt.Printf("模拟 %s %s，合计 %d 分，%d 到期\n", q.Offer.InstanceType, q.Offer.Zone, q.Cost.TotalFen, q.ValidUntil)
	for _, rejected := range result.Rejected {
		for _, issue := range rejected.Reasons {
			fmt.Printf("拒绝 [%d] %s，%s\n", rejected.Index, issue.Code, issue.Detail)
		}
	}
	// Output:
	// 模拟 DEMO.A ap-guangzhou-3，合计 13 分，1800000060 到期
	// 拒绝 [0] charge_type，仅接受明确指定的 SPOTPAID，禁止回退
	// 拒绝 [1] expired，报价已于 1800000000 过期，须更新快照
	// 拒绝 [2] budget，计算 7 分、磁盘 5 分、带宽 2 分，合计 14 分超过上限 13 分
}
