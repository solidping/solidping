package degraded

import (
	"math"
	"slices"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The automatic form of the slow rule (spec 2026-12-26-04): a probe is slow when
// it took longer than
//
//	max(SlowFactor x usual, usual + SlowFloorMs)
//
// where "usual" is the median response time of the check in that region.
// Constants, not settings: someone who wants another sensitivity sets a fixed
// threshold. Both values come from a replay of production results, see
// wiki/features/degraded-detection.md before changing them.
const (
	SlowFactor  = 4
	SlowFloorMs = 1000
)

// MinBaselineSamples is how many successful probes a region needs before its
// median means anything. Below it the region has no baseline and none of its
// probes is ever slow.
const MinBaselineSamples = 20

// BaselineBin is the bin width of the aggregate ComputeBaseline reads.
const BaselineBin = time.Hour

// SlowLimitMs is the duration above which a probe is slower than usual.
func SlowLimitMs(usualMs int) int {
	return max(SlowFactor*usualMs, usualMs+SlowFloorMs)
}

// ComputeBaseline reduces response-time bins to the usual response time of each
// region: the median of the bins' medians, weighted by their successful probes.
//
// Two kinds of bins stay out: one with maintenance probes (planned work is not
// the usual state), and one where fewer than half of the probes succeeded (its
// median would be a timeout). The result is never nil.
func ComputeBaseline(bins []models.ResponseTimeBin) models.SlowBaseline {
	byRegion := map[string][]*models.ResponseTimeBin{}

	for i := range bins {
		bin := &bins[i]
		if bin.MaintTotal > 0 || bin.Up*2 < bin.Total || bin.Up == 0 || bin.DurationP50 == nil {
			continue
		}

		region := ""
		if bin.Region != nil {
			region = *bin.Region
		}

		byRegion[region] = append(byRegion[region], bin)
	}

	out := models.SlowBaseline{}

	for region, usable := range byRegion {
		samples := 0
		for _, bin := range usable {
			samples += bin.Up
		}

		if samples < MinBaselineSamples {
			continue
		}

		out[region] = models.SlowBaselineRegion{UsualMs: weightedMedianMs(usable, samples), Samples: samples}
	}

	return out
}

// weightedMedianMs picks the median of the bins' DurationP50 weighted by Up.
// `samples` is the sum of the weights. At least 1 ms: a sub-millisecond check
// would otherwise read "usually 0 ms".
func weightedMedianMs(bins []*models.ResponseTimeBin, samples int) int {
	slices.SortFunc(bins, func(a, b *models.ResponseTimeBin) int {
		switch {
		case *a.DurationP50 < *b.DurationP50:
			return -1
		case *a.DurationP50 > *b.DurationP50:
			return 1
		default:
			return 0
		}
	})

	index, seen := 0, bins[0].Up
	for seen*2 < samples {
		index++
		seen += bins[index].Up
	}

	return max(1, int(math.Round(float64(*bins[index].DurationP50))))
}
