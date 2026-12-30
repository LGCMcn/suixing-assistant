package ecsplan_test

import (
	"encoding/json"
	"math"
	"slices"
	"testing"

	"personal.assistant/settings/internal/ecsplan"
)

func checkResult(t *testing.T, got ecsplan.Result, status string) {
	t.Helper()
	if !got.Simulated || got.Status != status || got.Reason == "" ||
		got.Candidates == nil || got.Rejected == nil || (len(got.Candidates) > 0) != (status == "planned") {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestCostAndLimits(t *testing.T) {
	for _, strategy := range []string{ecsplan.SpotWithPriceLimit, ecsplan.SpotAsPriceGo} {
		t.Run(strategy, func(t *testing.T) {
			req, snap := sample()
			req.SpotStrategy, snap.Offers[0].SpotStrategy = strategy, strategy
			got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
			checkResult(t, got, "planned")
			want := ecsplan.Cost{InstanceFen: 10, DiskFen: 3, BandwidthFen: 2, TotalFen: 15}
			if got.Candidates[0].Cost != want || got.Candidates[0].Offer != snap.Offers[0] {
				t.Fatalf("wrong quote at exact cap and budget: %+v", got)
			}

			req.BudgetFen--
			got = ecsplan.Evaluate(req, snap, snap.CapturedAt)
			checkResult(t, got, "blocked")
			if !slices.Equal(got.Rejected, []ecsplan.Rejection{{Index: 0, Code: "over_budget", TotalFen: 15}}) {
				t.Fatalf("disk and bandwidth must count toward budget: %+v", got)
			}

			req.BudgetFen, req.MaxSpotHourlyFen = 1000, 38
			got = ecsplan.Evaluate(req, snap, snap.CapturedAt)
			checkResult(t, got, "blocked")
			if len(got.Rejected) != 1 || got.Rejected[0].Code != "price_limit" {
				t.Fatalf("hourly cap must apply before the budget: %+v", got)
			}
		})
	}
}

func TestNoFallback(t *testing.T) {
	req, snap := sample()
	soldOut := snap.Offers[0]
	soldOut.InstanceStatus = "SoldOut"
	ordinary := snap.Offers[0]
	ordinary.SpotStrategy, ordinary.InstanceHourlyFen = "NoSpot", 1
	market := ordinary
	market.SpotStrategy = ecsplan.SpotAsPriceGo
	elsewhere := snap.Offers[0]
	elsewhere.RegionID, elsewhere.ZoneID = "demo-bay-2", "demo-bay-2-a"
	snap.Offers = []ecsplan.Offer{soldOut, ordinary, market, elsewhere}
	got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
	checkResult(t, got, "blocked")
	want := []ecsplan.Rejection{
		{Index: 0, Code: "unavailable"},
		{Index: 1, Code: "strategy_mismatch"},
		{Index: 2, Code: "strategy_mismatch"},
		{Index: 3, Code: "region_mismatch"},
	}
	if !slices.Equal(got.Rejected, want) {
		t.Fatalf("unexpected rejections: %+v", got.Rejected)
	}
}

func TestRankByTotalThenHourlyPriceZoneAndType(t *testing.T) {
	req, snap := sample()
	req.BudgetFen = 100
	base := snap.Offers[0]
	expensiveDisk := base
	expensiveDisk.InstanceHourlyFen, expensiveDisk.DiskHourlyFen = 1, 60
	lowerRate := base
	lowerRate.InstanceHourlyFen, lowerRate.ZoneID = 38, "demo-bay-b"
	first := lowerRate
	first.ZoneID = "demo-bay-a"
	larger := first
	larger.InstanceType, larger.MemoryGiB = "ecs.demo.xlarge", 8
	soldOut := first
	soldOut.ZoneStatus = "SoldOut"
	snap.Offers = []ecsplan.Offer{expensiveDisk, soldOut, base, lowerRate, larger, first}
	before := slices.Clone(snap.Offers)
	got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
	checkResult(t, got, "planned")
	if !slices.Equal(snap.Offers, before) || !slices.Equal(got.Rejected, []ecsplan.Rejection{{Index: 1, Code: "unavailable"}}) {
		t.Fatalf("changed snapshot or lost rejection: %+v", got)
	}
	want := []ecsplan.Offer{first, larger, lowerRate, base, expensiveDisk}
	if len(got.Candidates) != len(want) {
		t.Fatalf("got %d candidates, want %d", len(got.Candidates), len(want))
	}
	for i, o := range want {
		if got.Candidates[i].Offer != o {
			t.Fatalf("rank %d: got %+v, want %+v", i, got.Candidates[i].Offer, o)
		}
	}
}

func TestOfferRejections(t *testing.T) {
	tests := []struct {
		name, code string
		change     func(*ecsplan.Offer)
	}{
		{"case-sensitive region", "region_mismatch", func(o *ecsplan.Offer) { o.RegionID = "DEMO-BAY" }},
		{"missing strategy", "strategy_mismatch", func(o *ecsplan.Offer) { o.SpotStrategy = "" }},
		{"subscription", "strategy_mismatch", func(o *ecsplan.Offer) { o.InstanceChargeType = "PrePaid" }},
		{"unknown zone stock", "unavailable", func(o *ecsplan.Offer) { o.ZoneStatus = "" }},
		{"unknown instance stock", "unavailable", func(o *ecsplan.Offer) { o.InstanceStatus = "Unknown" }},
		{"no zone", "invalid_offer", func(o *ecsplan.Offer) { o.ZoneID = "" }},
		{"no type", "invalid_offer", func(o *ecsplan.Offer) { o.InstanceType = " " }},
		{"no disk", "invalid_offer", func(o *ecsplan.Offer) { o.SystemDiskCategory = "" }},
		{"missing memory", "invalid_offer", func(o *ecsplan.Offer) { o.MemoryGiB = 0 }},
		{"cpu", "spec_mismatch", func(o *ecsplan.Offer) { o.VCPU = 1 }},
		{"memory", "spec_mismatch", func(o *ecsplan.Offer) { o.MemoryGiB = 2 }},
		{"disk", "spec_mismatch", func(o *ecsplan.Offer) { o.SystemDiskGiB++ }},
		{"bandwidth", "spec_mismatch", func(o *ecsplan.Offer) { o.BandwidthMbps-- }},
		{"missing rate", "invalid_price", func(o *ecsplan.Offer) { o.InstanceHourlyFen = 0 }},
		{"negative disk", "invalid_price", func(o *ecsplan.Offer) { o.DiskHourlyFen = -1 }},
		{"unknown network rate", "invalid_price", func(o *ecsplan.Offer) { o.BandwidthHourlyFen = 0 }},
		{"negative network", "invalid_price", func(o *ecsplan.Offer) { o.BandwidthHourlyFen = -1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, snap := sample()
			tt.change(&snap.Offers[0])
			got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
			checkResult(t, got, "blocked")
			if !slices.Equal(got.Rejected, []ecsplan.Rejection{{Code: tt.code}}) {
				t.Fatalf("got %+v, want %s", got.Rejected, tt.code)
			}
		})
	}
}

func TestNoPublicBandwidth(t *testing.T) {
	req, snap := sample()
	req.BandwidthMbps, req.DurationSeconds, req.BudgetFen = 0, 1, 2
	snap.Offers[0].BandwidthMbps = 0
	got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
	checkResult(t, got, "blocked")
	snap.Offers[0].BandwidthHourlyFen = 0
	got = ecsplan.Evaluate(req, snap, snap.CapturedAt)
	checkResult(t, got, "planned")
	if got.Candidates[0].Cost != (ecsplan.Cost{InstanceFen: 1, DiskFen: 1, TotalFen: 2}) {
		t.Fatalf("wrong one-second estimate: %+v", got)
	}
}

func TestRequestGuards(t *testing.T) {
	for name, change := range map[string]func(*ecsplan.Request){
		"blank region":       func(r *ecsplan.Request) { r.RegionID = " " },
		"padded region":      func(r *ecsplan.Request) { r.RegionID += " " },
		"missing strategy":   func(r *ecsplan.Request) { r.SpotStrategy = "" },
		"ordinary":           func(r *ecsplan.Request) { r.SpotStrategy = "NoSpot" },
		"unknown":            func(r *ecsplan.Request) { r.SpotStrategy = "Spot" },
		"missing cap":        func(r *ecsplan.Request) { r.MaxSpotHourlyFen = 0 },
		"negative budget":    func(r *ecsplan.Request) { r.BudgetFen = -1 },
		"zero duration":      func(r *ecsplan.Request) { r.DurationSeconds = 0 },
		"negative duration":  func(r *ecsplan.Request) { r.DurationSeconds = -1 },
		"missing disk":       func(r *ecsplan.Request) { r.SystemDiskGiB = 0 },
		"negative bandwidth": func(r *ecsplan.Request) { r.BandwidthMbps = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			req, snap := sample()
			change(&req)
			snap.Offers[0].RegionID, snap.Offers[0].SpotStrategy = req.RegionID, req.SpotStrategy
			got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
			checkResult(t, got, "blocked")
			if len(got.Rejected) != 0 {
				t.Fatalf("invalid request should stop before ranking: %+v", got)
			}
		})
	}
	req, snap := sample()
	req.BudgetFen = 0
	got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
	checkResult(t, got, "blocked")
	if len(got.Rejected) != 1 || got.Rejected[0].Code != "over_budget" {
		t.Fatalf("zero budget must not disable budget checks: %+v", got)
	}
}

func TestSnapshotExpiry(t *testing.T) {
	req, snap := sample()
	for _, tc := range []struct {
		captured, now int64
		status        string
		expires       int64
	}{
		{100, 100, "planned", 160},
		{100, 159, "planned", 160},
		{100, 160, "blocked", 160},
		{100, 161, "blocked", 160},
		{100, 99, "blocked", 0},
		{0, 0, "blocked", 0},
		{math.MaxInt64 - 59, math.MaxInt64, "blocked", 0},
	} {
		snap.CapturedAt = tc.captured
		got := ecsplan.Evaluate(req, snap, tc.now)
		checkResult(t, got, tc.status)
		if got.ExpiresAt != tc.expires || len(got.Rejected) != 0 {
			t.Fatalf("bad expiry for %+v: %+v", tc, got)
		}
	}
	snap.CapturedAt, snap.Offers = 100, nil
	checkResult(t, ecsplan.Evaluate(req, snap, 100), "blocked")
}

func TestOverflowCannotReduceCost(t *testing.T) {
	req, snap := sample()
	req.BudgetFen, req.MaxSpotHourlyFen = math.MaxInt64, math.MaxInt64
	req.DurationSeconds = 3600
	snap.Offers[0].InstanceHourlyFen = math.MaxInt64 - 14
	got := ecsplan.Evaluate(req, snap, snap.CapturedAt)
	checkResult(t, got, "planned")
	if got.Candidates[0].Cost.TotalFen != math.MaxInt64 {
		t.Fatalf("wide product lost precision: %+v", got)
	}
	snap.Offers[0].InstanceHourlyFen++
	for _, seconds := range []int64{3600, 3601, math.MaxInt64} {
		req.DurationSeconds = seconds
		got = ecsplan.Evaluate(req, snap, snap.CapturedAt)
		checkResult(t, got, "blocked")
		if !slices.Equal(got.Rejected, []ecsplan.Rejection{{Code: "cost_overflow"}}) {
			t.Fatalf("overflow at %d s: %+v", seconds, got)
		}
	}
}

func TestSimulationJSON(t *testing.T) {
	req, snap := sample()
	for _, budget := range []int64{15, 14} {
		req.BudgetFen = budget
		raw, err := json.Marshal(ecsplan.Evaluate(req, snap, snap.CapturedAt))
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["simulated"]) != "true" || string(fields["expiresAt"]) != "1798588860" ||
			len(fields["reason"]) <= 2 {
			t.Fatalf("incomplete simulation metadata: %s", raw)
		}
		if (budget == 14 && string(fields["candidates"]) != "[]") || (budget == 15 && string(fields["rejected"]) != "[]") {
			t.Fatalf("missing empty list: %s", raw)
		}
		var decoded ecsplan.Result
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if budget == 15 {
			checkResult(t, decoded, "planned")
			if decoded.Candidates[0].Cost.TotalFen != 15 {
				t.Fatalf("wrong simulated total: %s", raw)
			}
		} else {
			checkResult(t, decoded, "blocked")
			if len(decoded.Rejected) != 1 || decoded.Rejected[0].TotalFen != 15 {
				t.Fatalf("missing over-budget total: %s", raw)
			}
		}
	}
}
