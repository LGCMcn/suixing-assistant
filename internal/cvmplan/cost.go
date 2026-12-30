package cvmplan

import "math/big"

// Rates are fictional hourly prices in fen. Compute covers CPU and memory only.
type Rates struct {
	ComputeFenPerHour       int64
	DiskFenPerGiBHour       int64
	BandwidthFenPerMbpsHour int64
}

// Cost is the sum of three independently rounded charges for one attempt.
type Cost struct {
	ComputeFen, DiskFen, BandwidthFen, TotalFen int64
}

func estimate(r Request, rates Rates) (Cost, *Issue) {
	if rates.ComputeFenPerHour <= 0 || rates.DiskFenPerGiBHour <= 0 ||
		rates.BandwidthFenPerMbpsHour < 0 || (r.BandwidthMbps > 0 && rates.BandwidthFenPerMbpsHour == 0) {
		return Cost{}, &Issue{Code: "rates", Detail: "单价为负或所需计费项缺少正单价"}
	}

	// Products can exceed int64 even when the rounded price fits. All terms
	// are nonnegative, so checking the sum also bounds each individual charge.
	line := func(rate, units int64) *big.Int {
		n := new(big.Int).Mul(big.NewInt(rate), big.NewInt(units))
		n.Mul(n, big.NewInt(r.DurationSeconds))
		n.Add(n, big.NewInt(3599))
		return n.Quo(n, big.NewInt(3600))
	}
	compute := line(rates.ComputeFenPerHour, 1)
	disk := line(rates.DiskFenPerGiBHour, r.DiskGiB)
	bandwidth := line(rates.BandwidthFenPerMbpsHour, r.BandwidthMbps)
	total := new(big.Int).Add(compute, disk)
	total.Add(total, bandwidth)
	if !total.IsInt64() {
		return Cost{}, &Issue{Code: "overflow", Detail: "模拟总价超出 int64 分的范围"}
	}
	return Cost{
		ComputeFen: compute.Int64(), DiskFen: disk.Int64(),
		BandwidthFen: bandwidth.Int64(), TotalFen: total.Int64(),
	}, nil
}
