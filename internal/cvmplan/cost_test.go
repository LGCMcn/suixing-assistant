package cvmplan_test

import (
	"math"
	"testing"

	"personal.assistant/settings/internal/cvmplan"
)

func TestPerLineRoundingAndBudget(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		seconds, compute, disk, bandwidth, total int64
	}{
		{"oneSecond", 1, 1, 1, 1, 3},
		{"quarterHour", 900, 6, 5, 2, 13},
		{"justUnderHour", 3599, 24, 20, 6, 50},
		{"exactHour", 3600, 24, 20, 6, 50},
		{"oneSecondOverHour", 3601, 25, 21, 7, 53},
		{"twoHours", 7200, 48, 40, 12, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, o := fixture()
			r.DurationSeconds, o.MaxDurationSeconds = tc.seconds, tc.seconds
			r.MaxCostFen = tc.total
			q := requireQuote(t, r, o, now)
			want := cvmplan.Cost{
				ComputeFen: tc.compute, DiskFen: tc.disk, BandwidthFen: tc.bandwidth, TotalFen: tc.total,
			}
			if q.Cost != want {
				t.Fatalf("got %+v, want %+v", q.Cost, want)
			}
			r.MaxCostFen--
			requireBlocked(t, r, o, now, "budget")
			r.MaxCostFen = 0
			requireBlocked(t, r, o, now, "budget")
		})
	}
}

func TestDiskAndPrivateNetwork(t *testing.T) {
	r, o := fixture()
	r.DiskGiB, r.BandwidthMbps = o.MaxDiskGiB, 0
	for _, rate := range []int64{0, 3} {
		o.Rates.BandwidthFenPerMbpsHour = rate
		q := requireQuote(t, r, o, now)
		if q.Cost.BandwidthFen != 0 || q.Cost.DiskFen != 25 || q.Cost.TotalFen != 31 {
			t.Fatalf("incorrect private-only quote: %+v", q)
		}
	}
	r.DiskGiB++
	requireBlocked(t, r, o, now, "disk_size")
}

func TestCostOverflowAndLargestValidBudget(t *testing.T) {
	r, o := fixture()
	r.BandwidthMbps, r.MaxCostFen = 0, math.MaxInt64
	r.DurationSeconds, o.MaxDurationSeconds = 3600, 3600
	// The intermediate product overflows int64, but the total exactly fits.
	o.Rates.ComputeFenPerHour = math.MaxInt64 - r.DiskGiB
	q := requireQuote(t, r, o, now)
	if q.Cost.TotalFen != math.MaxInt64 || q.Cost.ComputeFen != o.Rates.ComputeFenPerHour {
		t.Fatalf("largest valid total: %+v", q.Cost)
	}
	o.Rates.ComputeFenPerHour++
	requireBlocked(t, r, o, now, "overflow")

	r, o = fixture()
	r.MaxCostFen = math.MaxInt64
	r.DurationSeconds, o.MaxDurationSeconds = math.MaxInt64, math.MaxInt64
	r.BandwidthMbps, o.MaxBandwidthMbps = math.MaxInt64, math.MaxInt64
	o.Rates.BandwidthFenPerMbpsHour = math.MaxInt64
	requireBlocked(t, r, o, now, "overflow")
}
