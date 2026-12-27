package degraded_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/degraded"
)

func TestSlowLimitMs(t *testing.T) {
	t.Parallel()

	for usual, limit := range map[int]int{
		20:   1020, // the floor governs a fast check
		200:  1200,
		333:  1333,
		334:  1336, // from here on the factor does
		2000: 8000,
	} {
		require.Equal(t, limit, degraded.SlowLimitMs(usual), "usual %d ms", usual)
	}
}

// bin builds one healthy hour of a region.
func bin(region string, up int, p50 float32) models.ResponseTimeBin {
	return models.ResponseTimeBin{Region: &region, Total: up, Up: up, DurationP50: &p50}
}

func TestComputeBaseline(t *testing.T) {
	t.Parallel()

	noRegion := bin("", 30, 90)
	noRegion.Region = nil

	maintenance := bin("eu", 60, 9000)
	maintenance.MaintTotal = 1

	failing := bin("eu", 29, 30000)
	failing.Total = 60

	halfUp := bin("eu", 30, 210)
	halfUp.Total = 60

	noDuration := bin("eu", 60, 0)
	noDuration.DurationP50 = nil

	cases := map[string]struct {
		bins []models.ResponseTimeBin
		want models.SlowBaseline
	}{
		"nothing": {nil, models.SlowBaseline{}},
		"one region per entry": {
			[]models.ResponseTimeBin{bin("eu", 60, 50), bin("us", 60, 900), noRegion},
			models.SlowBaseline{
				"eu": {UsualMs: 50, Samples: 60}, "us": {UsualMs: 900, Samples: 60}, "": {UsualMs: 90, Samples: 30},
			},
		},
		"weighted by successful probes": {
			[]models.ResponseTimeBin{bin("eu", 5, 5000), bin("eu", 5, 6000), bin("eu", 60, 200)},
			models.SlowBaseline{"eu": {UsualMs: 200, Samples: 70}},
		},
		"19 probes are not enough": {
			[]models.ResponseTimeBin{bin("eu", 10, 200), bin("eu", 9, 200)}, models.SlowBaseline{},
		},
		"20 are": {
			[]models.ResponseTimeBin{bin("eu", 10, 200), bin("eu", 10, 200)},
			models.SlowBaseline{"eu": {UsualMs: 200, Samples: 20}},
		},
		"maintenance and mostly failed bins stay out": {
			[]models.ResponseTimeBin{maintenance, failing, noDuration, bin("eu", 20, 200)},
			models.SlowBaseline{"eu": {UsualMs: 200, Samples: 20}},
		},
		"a bin with half of its probes up counts": {
			[]models.ResponseTimeBin{halfUp}, models.SlowBaseline{"eu": {UsualMs: 210, Samples: 30}},
		},
		"a bin with no successful probe has no say": {
			[]models.ResponseTimeBin{bin("eu", 0, 1), bin("eu", 0, 1)}, models.SlowBaseline{},
		},
		"never 0 ms": {
			[]models.ResponseTimeBin{bin("eu", 20, 0.2)}, models.SlowBaseline{"eu": {UsualMs: 1, Samples: 20}},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, degraded.ComputeBaseline(tc.bins))
		})
	}
}

// TestEvaluateAutomaticSlowRule: every probe is compared with the limit of its
// own region, and a region without one is never slow.
func TestEvaluateAutomaticSlowRule(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	params := defaultParams()
	params.SlowAuto = true
	r.True(params.SlowRuleActive(), "no threshold is needed")

	in := func(region string, minutesAgo int, ms float64) degraded.Probe {
		p := probe(minutesAgo, models.ResultStatusUp, ms)
		p.Region = region

		return p
	}

	probes := []degraded.Probe{
		in("near", 1, 1100), in("far", 2, 1100), in("near", 3, 1100),
		in("far", 4, 1100), in("near", 5, 1100), in("far", 6, 2500),
	}

	r.False(degraded.Evaluate(probes, params, now).Slow.Fired, "no baseline yet")

	params.SlowLimits = map[string]int{"near": 1050, "far": 3600}
	out := degraded.Evaluate(probes, params, now)
	r.True(out.Slow.Fired)
	r.Equal(3, out.Slow.Matches, "only the near region's probes are slow")
	r.Equal("near", out.Slow.TopRegion)
	r.Zero(out.CleanStreak)

	// A tie goes to the first region by name, so the message is stable.
	params.SlowLimits["far"] = 1050
	r.Equal("far", degraded.Evaluate(probes, params, now).Slow.TopRegion)

	params.Slow = 0
	r.False(params.SlowRuleActive(), "M = 0 turns the rule off in every mode")
}
