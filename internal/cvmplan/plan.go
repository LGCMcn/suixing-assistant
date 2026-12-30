// Package cvmplan ranks simulated, single-instance CVM spot offers offline.
// All timestamps are Unix seconds. All monetary amounts are integer CNY fen.
package cvmplan

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	SpotPaid           = "SPOTPAID"
	MaxQuoteAgeSeconds = 60 // Local policy, independent of the estimated run time.
)

var (
	ErrInvalidRequest = errors.New("无效的模拟选型条件")
	ErrNoMatch        = errors.New("没有满足全部条件的模拟竞价候选")
)

// Request sets minimum compute resources and an exact disk and network configuration.
// Zones is a mandatory allowlist within Region. Zero bandwidth means private only.
type Request struct {
	Region                      string
	Zones                       []string
	CPU, MemoryGiB              int64
	DiskType                    string
	DiskGiB, BandwidthMbps      int64
	DurationSeconds, MaxCostFen int64
}

// Offer is one fictional inventory and price snapshot. MaxDurationSeconds is a
// simulation limit, never a promise that a spot instance won't be reclaimed.
type Offer struct {
	Simulated                              bool
	Region, Zone, InstanceType, ChargeType string
	Available, CPU, MemoryGiB              int64
	DiskType                               string
	MinDiskGiB, MaxDiskGiB                 int64
	MaxBandwidthMbps, MaxDurationSeconds   int64
	QuotedAt, ExpiresAt                    int64
	Rates                                  Rates
}

// Quote retains a copy of the input and the effective (exclusive) expiry.
type Quote struct {
	Offer                                   Offer
	DiskGiB, BandwidthMbps, DurationSeconds int64
	ValidUntil                              int64
	Cost                                    Cost
	Reason                                  string
}

// Rejection uses a zero-based index so even malformed snapshots are traceable.
type Rejection struct {
	Index              int
	Zone, InstanceType string
	Reasons            []Issue
}

// Issue separates a stable code from its human-readable explanation.
type Issue struct {
	Code, Detail string
}

// Result.Ranked[0] is the recommendation only when Select returns a nil error.
type Result struct {
	Simulated               bool
	EvaluatedAt             int64
	Ranked                  []Quote
	Rejected                []Rejection
	Uncertainty, Exclusions string
}

func (r Request) validate(now int64) error {
	switch {
	case now <= 0:
		return fmt.Errorf("%w：评估时间须为正 Unix 秒", ErrInvalidRequest)
	case strings.TrimSpace(r.Region) == "" || len(r.Zones) == 0:
		return fmt.Errorf("%w：须指定地域和允许的可用区", ErrInvalidRequest)
	case r.CPU <= 0 || r.MemoryGiB <= 0 || r.DiskGiB <= 0 || strings.TrimSpace(r.DiskType) == "":
		return fmt.Errorf("%w：须指定正数核数、内存、盘容量和磁盘类型", ErrInvalidRequest)
	case r.DurationSeconds <= 0 || r.BandwidthMbps < 0 || r.MaxCostFen < 0:
		return fmt.Errorf("%w：预估时长须为正，带宽和费用上限不能为负", ErrInvalidRequest)
	}
	for _, zone := range r.Zones {
		number, ok := strings.CutPrefix(zone, r.Region+"-")
		if !ok || number == "" || strings.Trim(number, "0123456789") != "" {
			return fmt.Errorf("%w：可用区须为所选地域加连字符和数字", ErrInvalidRequest)
		}
	}
	return nil
}

// Select evaluates every snapshot without changing the inputs. It never falls
// back to another billing mode. On ErrNoMatch, Rejected still contains diagnostics.
func Select(r Request, offers []Offer, now int64) (Result, error) {
	result := Result{
		Simulated: true, EvaluatedAt: now, Ranked: []Quote{}, Rejected: []Rejection{},
		Uncertainty: "各项分别向上取整到分，合计舍入增量小于 3 分。库存、价格、占用时长和实际计费规则可能变化，竞价可被回收。",
		Exclusions:  "未含付费镜像、流量、额外盘和快照、对象存储、模型、税费、重试及超出预估时长的费用。",
	}
	if err := r.validate(now); err != nil {
		return result, err
	}
	for i, offer := range offers {
		q, issues := evaluate(r, offer, now)
		if len(issues) != 0 {
			result.Rejected = append(result.Rejected, Rejection{
				Index: i, Zone: offer.Zone, InstanceType: offer.InstanceType, Reasons: issues,
			})
			continue
		}
		result.Ranked = append(result.Ranked, q)
	}
	if len(result.Ranked) == 0 {
		return result, ErrNoMatch
	}
	slices.SortStableFunc(result.Ranked, func(a, b Quote) int {
		return cmp.Or(
			cmp.Compare(a.Cost.TotalFen, b.Cost.TotalFen),
			cmp.Compare(b.Offer.Available, a.Offer.Available),
			cmp.Compare(a.Offer.Zone, b.Offer.Zone),
			cmp.Compare(a.Offer.InstanceType, b.Offer.InstanceType),
		)
	})
	for i := range result.Ranked {
		q := &result.Ranked[i]
		q.Reason = q.explain(r, i+1, result.Ranked[0].Cost.TotalFen)
	}
	return result, nil
}

func (q Quote) explain(r Request, rank int, lowest int64) string {
	o := q.Offer
	var b strings.Builder
	fmt.Fprintf(&b, "模拟竞价第 %d 名，", rank)
	if q.Cost.TotalFen == lowest {
		b.WriteString("总价最低")
	} else {
		fmt.Fprintf(&b, "比最低价高 %d 分", q.Cost.TotalFen-lowest)
	}
	b.WriteString("。同价时库存多者优先，再按可用区、机型的字典序和输入顺序排列。")
	fmt.Fprintf(&b, "%s / %s 在允许范围内，%s 为 SPOTPAID，库存 %d 台。", o.Region, o.Zone, o.InstanceType, o.Available)
	fmt.Fprintf(&b, "%d 核、%d GiB 满足至少 %d 核、%d GiB。", o.CPU, o.MemoryGiB, r.CPU, r.MemoryGiB)
	fmt.Fprintf(&b, "%s %d GiB 在 %d–%d GiB 内。", o.DiskType, r.DiskGiB, o.MinDiskGiB, o.MaxDiskGiB)
	fmt.Fprintf(&b, "带宽 %d/%d Mbps，时长 %d/%d 秒。", r.BandwidthMbps, o.MaxBandwidthMbps, r.DurationSeconds, o.MaxDurationSeconds)
	fmt.Fprintf(&b, "计算 %d 分、磁盘 %d 分、带宽 %d 分，", q.Cost.ComputeFen, q.Cost.DiskFen, q.Cost.BandwidthFen)
	fmt.Fprintf(&b, "合计 %d 分 ≤ 上限 %d 分。%d 到期。", q.Cost.TotalFen, r.MaxCostFen, q.ValidUntil)
	return b.String()
}

func evaluate(r Request, o Offer, now int64) (Quote, []Issue) {
	var issues []Issue
	reject := func(code, format string, args ...any) {
		issues = append(issues, Issue{Code: code, Detail: fmt.Sprintf(format, args...)})
	}
	if !o.Simulated {
		reject("simulation", "缺少模拟标记")
	}
	if o.ChargeType != SpotPaid {
		reject("charge_type", "仅接受明确指定的 SPOTPAID，禁止回退")
	}
	if strings.TrimSpace(o.InstanceType) == "" {
		reject("instance_type", "缺少机型")
	}
	until := o.ExpiresAt
	if o.QuotedAt <= 0 || until <= o.QuotedAt || o.QuotedAt > now {
		reject("quote_time", "报价时间无效或尚未生效")
	} else {
		// Compare the interval first so addition cannot overflow near MaxInt64.
		if until-o.QuotedAt > MaxQuoteAgeSeconds {
			until = o.QuotedAt + MaxQuoteAgeSeconds
		}
		if now >= until {
			reject("expired", "报价已于 %d 过期，须更新快照", until)
		}
	}
	if o.Region != r.Region {
		reject("region", "地域 %s 不符合 %s", o.Region, r.Region)
	}
	if !slices.Contains(r.Zones, o.Zone) {
		reject("zone", "可用区 %s 不在允许列表 %v 内", o.Zone, r.Zones)
	}
	if o.Available <= 0 {
		reject("stock", "无可用库存（%d 台）", o.Available)
	}
	if o.CPU < r.CPU {
		reject("cpu", "%d 核低于 %d 核", o.CPU, r.CPU)
	}
	if o.MemoryGiB < r.MemoryGiB {
		reject("memory", "内存 %d GiB 低于 %d GiB", o.MemoryGiB, r.MemoryGiB)
	}
	if o.DiskType != r.DiskType {
		reject("disk_type", "磁盘类型 %s 不符合 %s", o.DiskType, r.DiskType)
	}
	if o.MinDiskGiB <= 0 || r.DiskGiB < o.MinDiskGiB || r.DiskGiB > o.MaxDiskGiB {
		reject("disk_size", "磁盘范围 %d–%d GiB 无效或不支持 %d GiB", o.MinDiskGiB, o.MaxDiskGiB, r.DiskGiB)
	}
	if r.BandwidthMbps > o.MaxBandwidthMbps {
		reject("bandwidth", "所需 %d Mbps 超过上限 %d Mbps", r.BandwidthMbps, o.MaxBandwidthMbps)
	}
	if r.DurationSeconds > o.MaxDurationSeconds {
		reject("duration", "预估 %d 秒超过模拟上限 %d 秒", r.DurationSeconds, o.MaxDurationSeconds)
	}
	if len(issues) != 0 {
		return Quote{}, issues
	}
	cost, issue := estimate(r, o.Rates)
	if issue != nil {
		return Quote{}, []Issue{*issue}
	}
	if cost.TotalFen > r.MaxCostFen {
		reject("budget", "计算 %d 分、磁盘 %d 分、带宽 %d 分，合计 %d 分超过上限 %d 分",
			cost.ComputeFen, cost.DiskFen, cost.BandwidthFen, cost.TotalFen, r.MaxCostFen)
		return Quote{}, issues
	}
	return Quote{Offer: o, ValidUntil: until, Cost: cost, DiskGiB: r.DiskGiB,
		BandwidthMbps: r.BandwidthMbps, DurationSeconds: r.DurationSeconds}, nil
}
