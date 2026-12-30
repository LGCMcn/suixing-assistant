package cvmplan_test

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"personal.assistant/settings/internal/cvmplan"
)

const now int64 = 1_800_000_000

func fixture() (cvmplan.Request, cvmplan.Offer) {
	r := cvmplan.Request{
		Region: "ap-guangzhou", Zones: []string{"ap-guangzhou-3", "ap-guangzhou-4"},
		CPU: 2, MemoryGiB: 4, DiskType: "DEMO_SSD", DiskGiB: 20,
		BandwidthMbps: 2, DurationSeconds: 900, MaxCostFen: 1000,
	}
	o := cvmplan.Offer{
		Simulated: true, Region: r.Region, Zone: r.Zones[0], InstanceType: "DEMO.B", ChargeType: "SPOTPAID",
		Available: 1, CPU: 2, MemoryGiB: 4, DiskType: r.DiskType, MinDiskGiB: 20, MaxDiskGiB: 100,
		MaxBandwidthMbps: 2, MaxDurationSeconds: 900, QuotedAt: now, ExpiresAt: now + 60,
		Rates: cvmplan.Rates{ComputeFenPerHour: 24, DiskFenPerGiBHour: 1, BandwidthFenPerMbpsHour: 3},
	}
	return r, o
}

func requireQuote(t *testing.T, r cvmplan.Request, o cvmplan.Offer, at int64) cvmplan.Quote {
	t.Helper()
	got, err := cvmplan.Select(r, []cvmplan.Offer{o}, at)
	if err != nil || len(got.Ranked) != 1 || len(got.Rejected) != 0 || !got.Simulated || got.EvaluatedAt != at {
		t.Fatalf("Select = %+v, %v", got, err)
	}
	q := got.Ranked[0]
	if q.Offer != o || q.DiskGiB != r.DiskGiB || q.DurationSeconds != r.DurationSeconds ||
		q.BandwidthMbps != r.BandwidthMbps || q.ValidUntil <= at || q.ValidUntil > o.ExpiresAt {
		t.Fatalf("inconsistent quote: %+v", q)
	}
	return q
}

func requireBlocked(t *testing.T, r cvmplan.Request, o cvmplan.Offer, at int64, codes ...string) {
	t.Helper()
	got, err := cvmplan.Select(r, []cvmplan.Offer{o}, at)
	if !errors.Is(err, cvmplan.ErrNoMatch) || len(got.Ranked) != 0 || len(got.Rejected) != 1 {
		t.Fatalf("expected refusal, got %+v, %v", got, err)
	}
	rej := got.Rejected[0]
	if rej.Index != 0 || rej.InstanceType != o.InstanceType || rej.Zone != o.Zone {
		t.Fatalf("wrong rejection identity: %+v", rej)
	}
	var actual []string
	for _, reason := range rej.Reasons {
		if reason.Detail == "" {
			t.Errorf("missing detail for %q", reason.Code)
		}
		actual = append(actual, reason.Code)
	}
	if !slices.Equal(actual, codes) {
		t.Fatalf("wanted %v, got %+v", codes, rej.Reasons)
	}
}

func TestRankByTotalThenStockZoneTypeAndInputOrder(t *testing.T) {
	r, base := fixture()
	// Cheaper compute, but higher total after disk and bandwidth.
	expensive := base
	expensive.Rates.ComputeFenPerHour, expensive.Rates.DiskFenPerGiBHour = 20, 2
	expensive.Available = 100
	stock, otherZone, firstType, equal := base, base, base, base
	stock.Available, stock.Zone = 2, r.Zones[1]
	otherZone.Zone, otherZone.InstanceType = r.Zones[1], "DEMO.A"
	firstType.InstanceType = "DEMO.A"
	equal.CPU, equal.MemoryGiB = 8, 16
	soldOut := base
	soldOut.Available = 0
	offers := []cvmplan.Offer{expensive, soldOut, otherZone, base, equal, stock, firstType}
	before, zones := slices.Clone(offers), slices.Clone(r.Zones)
	got, err := cvmplan.Select(r, offers, now)
	want := []cvmplan.Offer{stock, firstType, base, equal, otherZone, expensive}
	if err != nil || len(got.Ranked) != len(want) || len(got.Rejected) != 1 || got.Rejected[0].Index != 1 {
		t.Fatalf("Select = %+v, %v", got, err)
	}
	for i, o := range want {
		if got.Ranked[i].Offer != o {
			t.Errorf("rank %d: got %+v, want %+v", i+1, got.Ranked[i].Offer, o)
		}
	}
	for _, part := range []string{"模拟竞价第 1 名", "总价最低", "库存 2 台", "ap-guangzhou-4", "SPOTPAID",
		"2 核", "4 GiB", "DEMO_SSD 20 GiB", "2/2 Mbps", "900/900 秒", "合计 13 分", "上限 1000 分", "1800000060 到期"} {
		if !strings.Contains(got.Ranked[0].Reason, part) {
			t.Errorf("missing %q in %q", part, got.Ranked[0].Reason)
		}
	}
	if !strings.Contains(got.Ranked[5].Reason, "比最低价高 4 分") || got.Uncertainty == "" || got.Exclusions == "" {
		t.Errorf("missing cost comparison or caveats: %+v", got)
	}
	t.Log(got.Ranked[0].Reason)
	t.Log(got.Ranked[5].Reason)
	t.Log(got.Uncertainty, got.Exclusions)
	again, err := cvmplan.Select(r, offers, now)
	if err != nil || !reflect.DeepEqual(again, got) || !slices.Equal(offers, before) || !slices.Equal(r.Zones, zones) {
		t.Fatal("selection must be deterministic and leave inputs unchanged")
	}
}

func TestNoFallback(t *testing.T) {
	r, o := fixture()
	for _, mode := range []string{"", "POSTPAID_BY_HOUR", "PREPAID", "spotpaid", "SPOTPAID ", "UNKNOWN"} {
		o.ChargeType = mode
		requireBlocked(t, r, o, now, "charge_type")
	}
	empty, err := cvmplan.Select(r, nil, now)
	if !errors.Is(err, cvmplan.ErrNoMatch) || empty.Ranked == nil || empty.Rejected == nil ||
		len(empty.Ranked) != 0 || len(empty.Rejected) != 0 {
		t.Fatalf("empty snapshot: %+v, %v", empty, err)
	}
}

func TestAllOffersRejectedTogether(t *testing.T) {
	r, spot := fixture()
	r.MaxCostFen = 13
	regular, stale, soldOut, expensive := spot, spot, spot, spot
	regular.ChargeType, regular.Rates.ComputeFenPerHour = "POSTPAID_BY_HOUR", 1
	stale.QuotedAt, stale.ExpiresAt = now-60, now
	soldOut.Available = 0
	expensive.Rates.ComputeFenPerHour = 28
	offers := []cvmplan.Offer{regular, stale, soldOut, expensive}
	result, err := cvmplan.Select(r, offers, now)
	if !errors.Is(err, cvmplan.ErrNoMatch) || len(result.Ranked) != 0 || len(result.Rejected) != len(offers) {
		t.Fatalf("unexpected fallback or missing rejection: %+v, %v", result, err)
	}
	for i, code := range []string{"charge_type", "expired", "stock", "budget"} {
		rej := result.Rejected[i]
		if rej.Index != i || len(rej.Reasons) != 1 || rej.Reasons[0].Code != code {
			t.Fatalf("expected %s at %d, got %+v", code, i, rej)
		}
		t.Logf("模拟拒绝 [%d] %s，%s", i, code, rej.Reasons[0].Detail)
	}
}

func TestOfferFilters(t *testing.T) {
	for _, tc := range []struct {
		code   string
		change func(*cvmplan.Offer)
	}{
		{"simulation", func(o *cvmplan.Offer) { o.Simulated = false }},
		{"instance_type", func(o *cvmplan.Offer) { o.InstanceType = " " }},
		{"region", func(o *cvmplan.Offer) { o.Region = "ap-shanghai" }},
		{"zone", func(o *cvmplan.Offer) { o.Zone = "ap-guangzhou-30" }},
		{"stock", func(o *cvmplan.Offer) { o.Available = 0 }},
		{"stock", func(o *cvmplan.Offer) { o.Available = -1 }},
		{"cpu", func(o *cvmplan.Offer) { o.CPU-- }},
		{"memory", func(o *cvmplan.Offer) { o.MemoryGiB-- }},
		{"disk_type", func(o *cvmplan.Offer) { o.DiskType = "DEMO_HDD" }},
		{"disk_size", func(o *cvmplan.Offer) { o.MinDiskGiB = 21 }},
		{"disk_size", func(o *cvmplan.Offer) { o.MinDiskGiB, o.MaxDiskGiB = 1, 19 }},
		{"disk_size", func(o *cvmplan.Offer) { o.MinDiskGiB = 0 }},
		{"disk_size", func(o *cvmplan.Offer) { o.MaxDiskGiB = 19 }},
		{"bandwidth", func(o *cvmplan.Offer) { o.MaxBandwidthMbps-- }},
		{"duration", func(o *cvmplan.Offer) { o.MaxDurationSeconds-- }},
		{"rates", func(o *cvmplan.Offer) { o.Rates.ComputeFenPerHour = 0 }},
		{"rates", func(o *cvmplan.Offer) { o.Rates.DiskFenPerGiBHour = -1 }},
		{"rates", func(o *cvmplan.Offer) { o.Rates.BandwidthFenPerMbpsHour = 0 }},
		{"rates", func(o *cvmplan.Offer) { o.Rates.BandwidthFenPerMbpsHour = -1 }},
	} {
		t.Run(tc.code, func(t *testing.T) {
			r, o := fixture()
			tc.change(&o)
			requireBlocked(t, r, o, now, tc.code)
		})
	}
	r, o := fixture()
	o.Available, o.CPU, o.MemoryGiB = 0, 1, 3
	requireBlocked(t, r, o, now, "stock", "cpu", "memory")
}

func TestValidityWindowAndReevaluation(t *testing.T) {
	r, o := fixture()
	o.ExpiresAt = now + 600
	q := requireQuote(t, r, o, now+59)
	if q.ValidUntil != now+60 {
		t.Fatalf("local validity cap ignored: %d", q.ValidUntil)
	}
	requireBlocked(t, r, q.Offer, now+60, "expired")
	o.ExpiresAt = now + 2
	requireQuote(t, r, o, now)
	requireQuote(t, r, o, now+1)
	requireBlocked(t, r, o, now+2, "expired")
	requireBlocked(t, r, o, now-1, "quote_time")
	for _, interval := range [][2]int64{{0, now + 60}, {now, now}, {now, now - 1}, {now, 0}, {math.MinInt64, math.MaxInt64}} {
		o.QuotedAt, o.ExpiresAt = interval[0], interval[1]
		requireBlocked(t, r, o, now, "quote_time")
	}
	o.QuotedAt, o.ExpiresAt = math.MaxInt64-5, math.MaxInt64
	requireQuote(t, r, o, math.MaxInt64-1)
	requireBlocked(t, r, o, math.MaxInt64, "expired")
}

func TestInvalidRequest(t *testing.T) {
	for name, change := range map[string]func(*cvmplan.Request){
		"region":            func(r *cvmplan.Request) { r.Region = "" },
		"noZones":           func(r *cvmplan.Request) { r.Zones = nil },
		"mixedRegions":      func(r *cvmplan.Request) { r.Zones[1] = "ap-shanghai-3" },
		"missingZoneNumber": func(r *cvmplan.Request) { r.Zones[0] = "ap-guangzhou-" },
		"badZone":           func(r *cvmplan.Request) { r.Zones[0] = "ap-guangzhou-3*" },
		"cpu":               func(r *cvmplan.Request) { r.CPU = 0 },
		"memory":            func(r *cvmplan.Request) { r.MemoryGiB = -1 },
		"diskType":          func(r *cvmplan.Request) { r.DiskType = "  " },
		"diskSize":          func(r *cvmplan.Request) { r.DiskGiB = 0 },
		"bandwidth":         func(r *cvmplan.Request) { r.BandwidthMbps = -1 },
		"duration":          func(r *cvmplan.Request) { r.DurationSeconds = 0 },
		"budget":            func(r *cvmplan.Request) { r.MaxCostFen = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			r, o := fixture()
			change(&r)
			got, err := cvmplan.Select(r, []cvmplan.Offer{o}, now)
			if !errors.Is(err, cvmplan.ErrInvalidRequest) || len(got.Ranked)+len(got.Rejected) != 0 {
				t.Fatalf("invalid request: %+v, %v", got, err)
			}
		})
	}
	r, o := fixture()
	if _, err := cvmplan.Select(r, []cvmplan.Offer{o}, 0); !errors.Is(err, cvmplan.ErrInvalidRequest) {
		t.Fatalf("invalid clock: %v", err)
	}
}
