// Package ecsplan evaluates fictional ECS spot offers without contacting a provider.
package ecsplan

import (
	"cmp"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"
)

const (
	SpotWithPriceLimit = "SpotWithPriceLimit"
	SpotAsPriceGo      = "SpotAsPriceGo"
	QuoteTTLSeconds    = 60
)

// Request describes one run. MaxSpotHourlyFen is a local ceiling on compute
// alone, including when following the market. BudgetFen covers all three items.
type Request struct {
	RegionID         string `json:"regionId"`
	SpotStrategy     string `json:"spotStrategy"`
	MaxSpotHourlyFen int64  `json:"maxSpotHourlyFen"`
	DurationSeconds  int64  `json:"durationSeconds"`
	BudgetFen        int64  `json:"budgetFen"`
	MinVCPU          int    `json:"minVcpu"`
	MinMemoryGiB     int    `json:"minMemoryGiB"`
	SystemDiskGiB    int    `json:"systemDiskGiB"`
	BandwidthMbps    int    `json:"bandwidthMbps"`
}

// Snapshot uses one Unix timestamp for stock and all prices.
type Snapshot struct {
	CapturedAt int64   `json:"capturedAt"`
	Offers     []Offer `json:"offers"`
}

// Offer is a pre-priced configuration. Each hourly price is for the entire
// indicated item, in CNY fen. No disk or network fees are included in compute.
type Offer struct {
	RegionID           string `json:"regionId"`
	ZoneID             string `json:"zoneId"`
	InstanceType       string `json:"instanceType"`
	InstanceChargeType string `json:"instanceChargeType"`
	SpotStrategy       string `json:"spotStrategy"`
	ZoneStatus         string `json:"zoneStatus"`
	InstanceStatus     string `json:"instanceStatus"`
	VCPU               int    `json:"vcpu"`
	MemoryGiB          int    `json:"memoryGiB"`
	SystemDiskCategory string `json:"systemDiskCategory"`
	SystemDiskGiB      int    `json:"systemDiskGiB"`
	BandwidthMbps      int    `json:"bandwidthMbps"`
	InstanceHourlyFen  int64  `json:"instanceHourlyFen"`
	DiskHourlyFen      int64  `json:"diskHourlyFen"`
	BandwidthHourlyFen int64  `json:"bandwidthHourlyFen"`
}

type Cost struct {
	InstanceFen  int64 `json:"instanceFen"`
	DiskFen      int64 `json:"diskFen"`
	BandwidthFen int64 `json:"bandwidthFen"`
	TotalFen     int64 `json:"totalFen"`
}

type Quote struct {
	Offer Offer `json:"offer"`
	Cost  Cost  `json:"cost"`
}

// Rejection identifies the original zero-based offer index. Only over_budget
// carries a total, since other failures do not need a complete cost estimate.
type Rejection struct {
	Index    int    `json:"index"`
	Code     string `json:"code"`
	TotalFen int64  `json:"totalFen,omitempty"`
}

// Result always describes a simulation. Candidates[0] is the recommendation
// when planned. A blocked result has no candidates.
type Result struct {
	Simulated  bool        `json:"simulated"`
	Status     string      `json:"status"`
	Reason     string      `json:"reason"`
	ExpiresAt  int64       `json:"expiresAt"`
	Candidates []Quote     `json:"candidates"`
	Rejected   []Rejection `json:"rejected"`
}

// Evaluate only uses the supplied data. Both now and ExpiresAt are Unix seconds.
// Re-evaluating the same snapshot cannot extend its validity.
func Evaluate(req Request, snap Snapshot, now int64) Result {
	result := Result{Simulated: true, Status: "blocked", Candidates: []Quote{}, Rejected: []Rejection{}}
	if snap.CapturedAt <= 0 || snap.CapturedAt > math.MaxInt64-QuoteTTLSeconds || now < snap.CapturedAt {
		result.Reason = "快照时间无效或晚于评估时间"
		return result
	}
	result.ExpiresAt = snap.CapturedAt + QuoteTTLSeconds
	switch {
	case now >= result.ExpiresAt:
		result.Reason = "报价已过期，需要新快照"
	case !validID(req.RegionID) || req.DurationSeconds <= 0 || req.BudgetFen < 0 ||
		req.MinVCPU < 0 || req.MinMemoryGiB < 0 || req.SystemDiskGiB <= 0 || req.BandwidthMbps < 0:
		result.Reason = "地域、时长、预算或规格要求无效"
	case req.SpotStrategy != SpotWithPriceLimit && req.SpotStrategy != SpotAsPriceGo:
		result.Reason = "必须明确指定抢占策略"
	case req.MaxSpotHourlyFen <= 0:
		result.Reason = "必须设置正数的实例小时价上限"
	case len(snap.Offers) == 0:
		result.Reason = "快照没有候选"
	}
	if result.Reason != "" {
		return result
	}

	for i, offer := range snap.Offers {
		cost, code := evaluateOffer(req, offer)
		if code != "" {
			result.Rejected = append(result.Rejected, Rejection{Index: i, Code: code, TotalFen: cost.TotalFen})
			continue
		}
		result.Candidates = append(result.Candidates, Quote{Offer: offer, Cost: cost})
	}
	if len(result.Candidates) == 0 {
		result.Reason = "没有满足全部条件的抢占式候选，请查看逐项拒绝原因"
		return result
	}

	slices.SortStableFunc(result.Candidates, func(a, b Quote) int {
		return cmp.Or(
			cmp.Compare(a.Cost.TotalFen, b.Cost.TotalFen),
			cmp.Compare(a.Offer.InstanceHourlyFen, b.Offer.InstanceHourlyFen),
			cmp.Compare(a.Offer.ZoneID, b.Offer.ZoneID),
			cmp.Compare(a.Offer.InstanceType, b.Offer.InstanceType),
		)
	})
	first := result.Candidates[0]
	result.Status = "planned"
	result.Reason = fmt.Sprintf("匹配地域、规格和抢占策略且有库存，实例每小时 %d 分，上限 %d 分。%d 个合格候选中最低总价 %d 分，预算 %d 分。",
		first.Offer.InstanceHourlyFen, req.MaxSpotHourlyFen, len(result.Candidates), first.Cost.TotalFen, req.BudgetFen)
	return result
}

func validID(s string) bool {
	return s != "" && strings.TrimSpace(s) == s
}

func evaluateOffer(req Request, o Offer) (Cost, string) {
	switch {
	case o.RegionID != req.RegionID:
		return Cost{}, "region_mismatch"
	case o.InstanceChargeType != "PostPaid" || o.SpotStrategy != req.SpotStrategy:
		return Cost{}, "strategy_mismatch"
	case o.ZoneStatus != "Available" || o.InstanceStatus != "Available":
		return Cost{}, "unavailable"
	case !validID(o.ZoneID) || !validID(o.InstanceType) || !validID(o.SystemDiskCategory) ||
		o.VCPU <= 0 || o.MemoryGiB <= 0:
		return Cost{}, "invalid_offer"
	case o.VCPU < req.MinVCPU || o.MemoryGiB < req.MinMemoryGiB ||
		o.SystemDiskGiB != req.SystemDiskGiB || o.BandwidthMbps != req.BandwidthMbps:
		return Cost{}, "spec_mismatch"
	case o.InstanceHourlyFen <= 0 || o.DiskHourlyFen <= 0 || o.BandwidthHourlyFen < 0 ||
		(o.BandwidthMbps == 0) != (o.BandwidthHourlyFen == 0):
		return Cost{}, "invalid_price"
	case o.InstanceHourlyFen > req.MaxSpotHourlyFen:
		return Cost{}, "price_limit"
	}

	compute, okCompute := prorate(o.InstanceHourlyFen, req.DurationSeconds)
	disk, okDisk := prorate(o.DiskHourlyFen, req.DurationSeconds)
	net, okNet := prorate(o.BandwidthHourlyFen, req.DurationSeconds)
	if !okCompute || !okDisk || !okNet || compute > math.MaxInt64-disk || compute+disk > math.MaxInt64-net {
		return Cost{}, "cost_overflow"
	}
	cost := Cost{InstanceFen: compute, DiskFen: disk, BandwidthFen: net, TotalFen: compute + disk + net}
	if cost.TotalFen > req.BudgetFen {
		return cost, "over_budget"
	}
	return cost, ""
}

// prorate rounds a nonnegative per-item estimate up to whole fen. Keep the
// full product so long durations can never wrap into a smaller estimate.
func prorate(hourlyFen, seconds int64) (int64, bool) {
	hi, lo := bits.Mul64(uint64(hourlyFen), uint64(seconds))
	if hi >= 3600 {
		return 0, false
	}
	q, rem := bits.Div64(hi, lo, 3600)
	if q > math.MaxInt64 || (q == math.MaxInt64 && rem != 0) {
		return 0, false
	}
	if rem != 0 {
		q++
	}
	return int64(q), true
}
