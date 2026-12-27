package degradedeval_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/degradedeval"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifications"
	"github.com/fclairamb/solidping/server/internal/notifier"
	"github.com/fclairamb/solidping/server/internal/testsupport"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
	"github.com/fclairamb/solidping/server/internal/utils/timeutils"
)

// The automatic form of the slow rule (spec 2026-12-26-04), end to end: raw
// results in, baseline on the check, degraded incidents out.

// countingDB counts (and can fail) the baseline aggregate.
type countingDB struct {
	db.Service
	refreshes int
	fail      bool
}

var errAggregate = errors.New("aggregate failed")

func (c *countingDB) AggregateResponseTimeBins(
	ctx context.Context, filter *models.ResponseTimeBinFilter,
) ([]models.ResponseTimeBin, error) {
	c.refreshes++

	if c.fail {
		return nil, errAggregate
	}

	return c.Service.AggregateResponseTimeBins(ctx, filter)
}

type slowSetup struct {
	db    *countingDB
	eval  *degradedeval.Service
	org   *models.Organization
	check *models.Check
	now   time.Time
}

func newSlowSetup(t *testing.T, configure func(*models.Check)) *slowSetup {
	t.Helper()

	dbSvc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	require.NoError(t, err)
	require.NoError(t, dbSvc.Initialize(t.Context()))
	t.Cleanup(func() { _ = dbSvc.Close() })

	return slowSetupOn(t, dbSvc, configure)
}

func slowSetupOn(t *testing.T, dbSvc db.Service, configure func(*models.Check)) *slowSetup {
	t.Helper()
	r := require.New(t)

	counting := &countingDB{Service: dbSvc}
	now := time.Now().UTC().Truncate(time.Hour)
	clk := clock.NewFake(now)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	jobs := jobsvc.NewService(dbSvc.DB(), dbSvc, notifier.NewLocalEventNotifier(), nil)
	incidentsSvc := incidents.NewService(counting, jobs, clk, nil)

	org := models.NewOrganization("slow-auto", "Slow Auto")
	r.NoError(dbSvc.CreateOrganization(t.Context(), org))

	check := models.NewCheck(org.UID, "acme", "http")
	check.Status = models.CheckStatusUp

	if configure != nil {
		configure(check)
	}

	r.NoError(dbSvc.CreateCheck(t.Context(), check))

	return &slowSetup{
		db: counting, eval: degradedeval.NewService(counting, incidentsSvc, clk, logger),
		org: org, check: check, now: now,
	}
}

// probe writes one raw result at s.now and moves on by `every`.
func (s *slowSetup) probe(
	t *testing.T, every time.Duration, status models.ResultStatus, durationMs float32, region string, maintenance bool,
) {
	t.Helper()

	result := models.NewResult(s.org.UID, s.check.UID, status, durationMs)
	result.PeriodStart = s.now
	result.Maintenance = maintenance

	if region != "" {
		result.Region = &region
	}

	require.NoError(t, s.db.CreateResult(t.Context(), result))

	s.now = s.now.Add(every)
}

// up writes `count` successful probes, one per minute, in no region.
func (s *slowSetup) up(t *testing.T, count int, durationMs float32) {
	t.Helper()

	for range count {
		s.probe(t, time.Minute, models.ResultStatusUp, durationMs, "", false)
	}
}

func (s *slowSetup) sweep(t *testing.T) {
	t.Helper()

	_, err := s.eval.EvaluateDegraded(t.Context(), s.now)
	require.NoError(t, err)
}

func (s *slowSetup) stored(t *testing.T) *models.Check {
	t.Helper()

	check, err := s.db.GetCheck(t.Context(), s.org.UID, s.check.UID)
	require.NoError(t, err)

	return check
}

func (s *slowSetup) degraded(t *testing.T) []*models.Incident {
	t.Helper()

	rows, _, err := s.db.ListIncidents(t.Context(), &models.ListIncidentsFilter{
		OrganizationUID: s.org.UID, CheckUIDs: []string{s.check.UID},
		Kinds: []string{models.IncidentKindDegraded}, Limit: 10,
	})
	require.NoError(t, err)

	return rows
}

// testOpensOnMuchSlower is the headline case, run on both databases: a check
// nobody configured, usually at 200 ms, opens after 3 probes at 1.5 s.
func testOpensOnMuchSlower(t *testing.T, s *slowSetup) {
	t.Helper()
	r := require.New(t)

	s.up(t, 60, 200)
	s.sweep(t)

	stored := s.stored(t)
	r.Equal(models.SlowBaseline{"": {UsualMs: 200, Samples: 60}}, stored.SlowBaseline)
	r.NotNil(stored.SlowBaselineAt)
	r.WithinDuration(s.now, *stored.SlowBaselineAt, time.Second)

	s.up(t, 2, 1500)
	s.sweep(t)
	r.Empty(s.degraded(t), "2 slow probes are not 3")

	s.up(t, 1, 1500)
	s.sweep(t)

	open := s.degraded(t)
	r.Len(open, 1)
	r.Equal("acme is degraded: 3 of the last 6 probes were much slower than usual (usually 200 ms)", *open[0].Title)
	r.Equal(incidents.TitleKeyDegradedSlowAuto, open[0].TitleI18n.Key)
	r.Equal(200, *open[0].TitleI18n.Params.UsualMs)
	r.Nil(open[0].TitleI18n.Params.ThresholdMs)
	r.Equal(
		map[string]incidents.DegradedBaselineRegion{"": {UsualMs: 200, LimitMs: 1200}},
		incidents.DegradedOpeningBaseline(open[0]),
	)
}

func TestSlowAutoOpensOnMuchSlower(t *testing.T) {
	t.Parallel()
	testOpensOnMuchSlower(t, newSlowSetup(t, nil))
}

func TestSlowAutoOpensOnMuchSlower_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	dbSvc, err := postgres.New(t.Context(), &postgres.Config{
		Embedded: true, Port: testsupport.FreePort(t), RunMode: "test",
	})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = dbSvc.Close() })

	if initErr := dbSvc.Initialize(t.Context()); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	testOpensOnMuchSlower(t, slowSetupOn(t, dbSvc, nil))
}

// TestSlowAutoStaysQuiet: every way a check must NOT open a slow incident.
func TestSlowAutoStaysQuiet(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		configure   func(*models.Check)
		history     int
		usual, slow float32
		refreshes   int
	}{
		"3x, but under the floor":        {nil, 60, 200, 600, 1},
		"over the floor, but under 4x":   {nil, 60, 2000, 5000, 1},
		"19 probes, no baseline":         {nil, 13, 200, 9000, 1},
		"turned off with degradedSlow 0": {func(c *models.Check) { c.DegradedSlow = intPtr(0) }, 60, 200, 9000, 0},
		"passive check":                  {func(c *models.Check) { c.Type = "heartbeat" }, 60, 200, 9000, 0},
		"a check from before the feature": {
			func(c *models.Check) { c.SlowAuto = false }, 60, 200, 9000, 0,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			s := newSlowSetup(t, tc.configure)
			s.up(t, tc.history, tc.usual)
			s.up(t, 6, tc.slow)
			s.sweep(t)

			r.Empty(s.degraded(t))
			r.Equal(tc.refreshes, s.db.refreshes)

			// The failure rule does not depend on any of it.
			for range 5 {
				s.probe(t, time.Minute, models.ResultStatusDown, 0, "", false)
			}

			s.sweep(t)
			r.Len(s.degraded(t), 1)
			r.Contains(*s.degraded(t)[0].Title, "5 failures")
		})
	}
}

// TestSlowAutoComparesEachRegionWithItself: the same duration is slow in the
// near region and normal in the far one.
func TestSlowAutoComparesEachRegionWithItself(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		slowIn string
		opens  bool
	}{{"near", true}, {"far", false}} {
		t.Run(tc.slowIn, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			s := newSlowSetup(t, nil)
			usual := map[string]float32{"near": 50, "far": 1100}

			for range 30 {
				for region, ms := range usual {
					s.probe(t, 30*time.Second, models.ResultStatusUp, ms, region, false)
				}
			}

			for range 3 {
				s.probe(t, 30*time.Second, models.ResultStatusUp, 1100, tc.slowIn, false)
			}

			s.sweep(t)

			if !tc.opens {
				r.Empty(s.degraded(t))

				return
			}

			r.Len(s.degraded(t), 1)
			r.Contains(*s.degraded(t)[0].Title, "(usually 50 ms)", "the region with the slow probes names the usual time")
		})
	}
}

// TestBaselineLeavesOutMaintenanceAndFailedHours goes through the real
// aggregate, so the counters ComputeBaseline reads are the ones it writes.
func TestBaselineLeavesOutMaintenanceAndFailedHours(t *testing.T) {
	t.Parallel()

	s := newSlowSetup(t, nil)

	for range 60 {
		s.probe(t, time.Minute, models.ResultStatusUp, 4000, "", true)
	}

	for i := range 60 {
		status := models.ResultStatusTimeout
		if i%3 == 0 {
			status = models.ResultStatusUp
		}

		s.probe(t, time.Minute, status, 10000, "", false)
	}

	s.up(t, 60, 200)
	s.sweep(t)

	require.Equal(t, models.SlowBaseline{"": {UsualMs: 200, Samples: 60}}, s.stored(t).SlowBaseline)
}

func TestBaselineIsRefreshedOncePerHour(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSlowSetup(t, nil)
	s.up(t, 60, 200)
	s.sweep(t)
	s.up(t, 1, 200)
	s.sweep(t)
	r.Equal(1, s.db.refreshes, "two sweeps a minute apart, one refresh")

	s.up(t, 60, 200)
	s.sweep(t)
	r.Equal(2, s.db.refreshes)
}

// TestBaselineReadFailureKeepsDetecting: the aggregate failing costs a refresh,
// never the evaluation.
func TestBaselineReadFailureKeepsDetecting(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSlowSetup(t, nil)
	s.up(t, 60, 200)
	s.sweep(t)

	s.db.fail = true
	s.up(t, 61, 200)
	s.up(t, 3, 1500)
	s.sweep(t)

	r.Equal(2, s.db.refreshes)
	r.Equal(60, s.stored(t).SlowBaseline[""].Samples, "the previous baseline is kept")
	r.Len(s.degraded(t), 1)
}

// slowdown runs a day at 200 ms, then the given time at 1.5 s, sweeping every
// 30 minutes.
func slowdown(t *testing.T, hours int) *slowSetup {
	t.Helper()

	const every = 10 * time.Minute

	s := newSlowSetup(t, func(c *models.Check) { c.Period = timeutils.Duration(every) })

	for range 24 * 6 {
		s.probe(t, every, models.ResultStatusUp, 200, "", false)
	}

	s.sweep(t)

	for i := range hours * 6 {
		s.probe(t, every, models.ResultStatusUp, 1500, "", false)

		if i%3 == 2 {
			s.sweep(t)
		}
	}

	return s
}

func TestShortSlowdownKeepsTheBaseline(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := slowdown(t, 2)
	r.Equal(200, s.stored(t).SlowBaseline[""].UsualMs)
	r.Len(s.degraded(t), 1)
	r.Equal(models.IncidentStateActive, s.degraded(t)[0].State)

	// Back to normal: it resolves the ordinary way, "steady again".
	for range 6 {
		s.probe(t, 10*time.Minute, models.ResultStatusUp, 200, "", false)
	}

	s.sweep(t)

	resolved := s.degraded(t)[0]
	r.Equal(models.IncidentStateResolved, resolved.State)
	r.False(notifications.DegradedInfoFor(resolved).HasNewUsual())
}

func TestLastingSlowdownBecomesTheNewUsual(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := slowdown(t, 14)
	r.Equal(1500, s.stored(t).SlowBaseline[""].UsualMs)

	rows := s.degraded(t)
	r.Len(rows, 1)
	r.Equal(models.IncidentStateResolved, rows[0].State, "it resolves on its own")

	info := notifications.DegradedInfoFor(rows[0])
	r.True(info.HasNewUsual())
	r.Equal(200, info.OldUsualMs)
	r.Equal(1500, info.NewUsualMs)

	// The incident still explains why it opened.
	r.Equal(200, info.UsualMs)
	r.Equal(1200, incidents.DegradedOpeningBaseline(rows[0])[""].LimitMs)
}

// TestFixedThresholdWinsOverAuto: a row holding both, which the API refuses,
// runs the number somebody typed.
func TestFixedThresholdWinsOverAuto(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s := newSlowSetup(t, func(c *models.Check) { c.SlowThresholdMs = intPtr(300) })
	s.up(t, 60, 200)
	s.up(t, 3, 400)
	s.sweep(t)

	r.Zero(s.db.refreshes)
	r.Len(s.degraded(t), 1)
	r.Contains(*s.degraded(t)[0].Title, "slower than 300ms")
}
