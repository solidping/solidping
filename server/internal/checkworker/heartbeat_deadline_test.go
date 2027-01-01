package checkworker

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/handlers/heartbeat"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/jobs/jobtypes"
	"github.com/fclairamb/solidping/server/internal/testsupport"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
	"github.com/fclairamb/solidping/server/internal/utils/timeutils"
)

// Spec 2027-01-01-07: heartbeats evaluated by deadline, from the signal to the
// incident, on a real database and with a controlled clock.

// deadlineEnv is a heartbeat, its ingest and its evaluator, on one clock.
type deadlineEnv struct {
	*passiveEvalEnv
	clock     *clock.Fake
	beats     *heartbeat.Service
	evaluator *PassiveEvaluator
	check     *models.Check
	loc       *time.Location
}

func ptrTo[T any](value T) *T { return &value }

// weekdayBackup is the job of the spec: 3:15 in Paris from Monday to Friday,
// with 30 minutes of grace and runs of 1 hour at most.
func weekdayBackup() models.HeartbeatSettings {
	return models.HeartbeatSettings{
		CronExpression: ptrTo("15 3 * * 1-5"), CronTimezone: ptrTo("Europe/Paris"),
		GraceSeconds: ptrTo(1800), MaxRunSeconds: ptrTo(3600),
	}
}

// newDeadlineEnv starts on Monday 5 January 2026, at 00:00 in Paris.
func newDeadlineEnv(t *testing.T, env *passiveEvalEnv, edit func(*models.Check)) *deadlineEnv {
	t.Helper()

	loc, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)

	start := time.Date(2026, 1, 5, 0, 0, 0, 0, loc)

	check := models.NewCheck(env.org.UID, "nightly-backup", string(checkerdef.CheckTypeHeartbeat))
	check.Config = models.JSONMap{"token": "secret-token"}
	check.Period = timeutils.Duration(72 * time.Hour)
	check.CreatedAt = start.AddDate(0, -1, 0)
	check.ConfirmationPeriodSeconds, check.RecoveryPeriodSeconds = 0, 0
	check.HeartbeatSettings = weekdayBackup()

	if edit != nil {
		edit(check)
	}

	require.NoError(t, env.db.CreateCheck(env.ctx, check))

	env.withJobs()

	out := &deadlineEnv{
		passiveEvalEnv: env, clock: clock.NewFake(start), check: check, loc: loc,
		beats: heartbeat.NewService(env.db, env.svc.Jobs, nil, nil, 0), evaluator: env.evaluator(t, "jobs-node-a"),
	}
	out.beats.SetClock(out.clock)
	out.evaluator.now = out.clock.Now

	return out
}

func (env *deadlineEnv) at(day, hour, minute int) time.Time {
	return time.Date(2026, 1, day, hour, minute, 0, 0, env.loc)
}

func (env *deadlineEnv) goTo(at time.Time) { env.clock.Advance(at.Sub(env.clock.Now())) }

func (env *deadlineEnv) beat(t *testing.T, status string) {
	t.Helper()

	require.NoError(t, env.beats.ReceiveHeartbeat(
		env.ctx, env.org.Slug, *env.check.Slug, "secret-token", status, "", 0, "test", "", "POST", nil))
}

// evaluate runs the evaluator at the current instant of the clock.
func (env *deadlineEnv) evaluate(t *testing.T) {
	t.Helper()

	env.makeDue(t, env.check)

	claimed, _, err := env.evaluator.RunOnce(env.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, claimed)
}

func (env *deadlineEnv) live(t *testing.T) *models.Check {
	t.Helper()

	return env.passiveEvalEnv.check(t, env.check.UID)
}

func (env *deadlineEnv) missed(t *testing.T) []*models.Result {
	t.Helper()

	return env.evaluations(t, env.check.UID)
}

func (env *deadlineEnv) requireIncidents(t *testing.T, total int, open bool) {
	t.Helper()

	require.Equal(t, total, env.incidentCount(t, env.check.UID))

	active, err := env.db.FindActiveIncidentByCheckUID(env.ctx, env.check.UID)
	require.Equal(t, open, err == nil && active != nil)
}

func requireSameTime(t *testing.T, want time.Time, got *time.Time) {
	t.Helper()

	require.NotNil(t, got)
	require.True(t, want.Equal(*got), "want %s, got %s", want, got)
}

// The week of the spec: the job does not run on Tuesday. One incident, opened
// on Tuesday at 3:45 and closed by the signal of Wednesday, nothing during the
// weekend.
func TestHeartbeatDeadline_TheWeekOfTheSpec(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	var opened []time.Time

	for now := env.at(5, 0, 0); now.Before(env.at(12, 3, 0)); now = now.Add(15 * time.Minute) {
		env.goTo(now)

		working := now.Weekday() != time.Saturday && now.Weekday() != time.Sunday
		if now.Hour() == 3 && now.Minute() == 15 && working && now.Day() != 6 {
			env.beat(t, "up")
		}

		before := env.incidentCount(t, env.check.UID)
		env.evaluate(t)

		if env.incidentCount(t, env.check.UID) > before {
			opened = append(opened, now)
		}
	}

	require.Len(t, opened, 1)
	require.True(t, env.at(6, 3, 45).Equal(opened[0]))
	env.requireIncidents(t, 1, false)

	rows := env.missed(t)
	require.Len(t, rows, 1, "an occurrence that was met writes no evaluation")
	require.Equal(t, int(models.ResultStatusDown), *rows[0].Status)
	require.Equal(t, "Heartbeat missed", rows[0].Output["message"])
	require.Equal(t, "2026-01-06T03:15:00+01:00", rows[0].Output["expectedAt"])
	require.Equal(t, "2026-01-06T03:45:00+01:00", rows[0].Output["deadlineAt"])
	require.Equal(t, "2026-01-07T03:15:00+01:00", rows[0].Output["nextExpectedAt"])
	require.Equal(t, "2026-01-05T03:15:00+01:00", rows[0].Output["lastSignalAt"])
	require.NotEmpty(t, rows[0].Output["lastSignalResultUid"])
	require.Equal(t, "Europe/Paris", rows[0].Output["timezone"])
	require.Equal(t, true, rows[0].Output["evaluation"])
}

func TestHeartbeatDeadline_SchedulesTheJobAtTheDeadline(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	env.evaluate(t)
	requireSameTime(t, env.at(5, 3, 15), env.live(t).ExpectedAt)
	requireSameTime(t, env.at(5, 3, 45), env.job(t, env.check.UID).ScheduledAt)

	// The signal leaves the job alone: at 3:45 it reads the state and moves on.
	env.goTo(env.at(5, 3, 20))
	env.beat(t, "up")
	requireSameTime(t, env.at(6, 3, 15), env.live(t).ExpectedAt)
	requireSameTime(t, env.at(5, 3, 45), env.job(t, env.check.UID).ScheduledAt)

	env.goTo(env.at(5, 3, 45))
	env.evaluate(t)
	require.Empty(t, env.missed(t))
	requireSameTime(t, env.at(6, 3, 45), env.job(t, env.check.UID).ScheduledAt)

	// A start brings the deadline forward: 1 hour, before the next one.
	env.goTo(env.at(5, 10, 0))
	env.beat(t, "running")
	requireSameTime(t, env.at(5, 11, 0), env.job(t, env.check.UID).ScheduledAt)
}

// A start received while the evaluator holds the job: the release must not put
// the job back on the later deadline it computed before.
func TestHeartbeatDeadline_AStartDuringALeaseKeepsItsDeadline(t *testing.T) {
	t.Parallel()

	base, ctx := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)
	env.makeDue(t, env.check)

	jobs, _, err := env.svc.CheckJobs.ClaimPassiveJobs(ctx, env.evaluator.worker.Load().UID, 1)
	require.NoError(t, err)
	require.Len(t, jobs, 1)

	// The lease is on the real clock, which is where the beat must land.
	env.goTo(time.Now())
	env.beat(t, "running")

	require.NoError(t, env.evaluator.evaluate(ctx, jobs[0], env.evaluator.worker.Load().UID))
	deadline := env.job(t, env.check.UID).ScheduledAt
	require.WithinDuration(t, env.clock.Now().Add(time.Hour), *deadline, time.Second)
}

func TestHeartbeatDeadline_LateSignalClosesTheIncident(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	env.evaluate(t)
	env.goTo(env.at(5, 3, 45))
	env.evaluate(t)
	env.requireIncidents(t, 1, true)
	require.Equal(t, models.CheckStatusDown, env.live(t).Status)

	env.goTo(env.at(5, 5, 0))
	env.beat(t, "up")
	env.requireIncidents(t, 1, false)
	require.Equal(t, models.CheckStatusUp, env.live(t).Status)
	require.Len(t, env.missed(t), 1, "the missed row stays")
	requireSameTime(t, env.at(6, 3, 15), env.live(t).ExpectedAt)
}

func TestHeartbeatDeadline_AFailureOpensAtOnceAndAnswers(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"down", "error"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()

			base, _ := newPassiveEvalEnv(t)
			env := newDeadlineEnv(t, base, nil)

			env.evaluate(t)
			env.goTo(env.at(5, 3, 16))
			env.beat(t, status)
			env.requireIncidents(t, 1, true)

			env.goTo(env.at(5, 3, 45))
			env.evaluate(t)
			require.Empty(t, env.missed(t))
		})
	}
}

func TestHeartbeatDeadline_RunTooLong(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	env.evaluate(t)
	env.goTo(env.at(5, 3, 15))
	env.beat(t, "running")

	env.goTo(env.at(5, 4, 14))
	env.evaluate(t)
	require.Empty(t, env.missed(t))

	env.goTo(env.at(5, 4, 15))
	env.evaluate(t)

	rows := env.missed(t)
	require.Len(t, rows, 1)
	require.Equal(t, int(models.ResultStatusTimeout), *rows[0].Status)
	require.Equal(t, "Run started but never completed", rows[0].Output["message"])
	require.Equal(t, "2026-01-05T03:15:00+01:00", rows[0].Output["runStarted"])
	require.NotContains(t, rows[0].Output, "expectedAt")
	env.requireIncidents(t, 1, true)

	env.goTo(env.at(5, 4, 16))
	env.evaluate(t)
	require.Len(t, env.missed(t), 1, "reported once")
}

func TestHeartbeatDeadline_ServerStopWritesOneRow(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	env.evaluate(t)
	env.goTo(env.at(9, 12, 0))
	env.evaluate(t)
	env.evaluate(t)

	rows := env.missed(t)
	require.Len(t, rows, 1)
	require.Equal(t, "2026-01-09T03:15:00+01:00", rows[0].Output["expectedAt"])
	requireSameTime(t, env.at(12, 3, 15), env.live(t).ExpectedAt)
}

func TestHeartbeatDeadline_PeriodWithGrace(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, func(check *models.Check) {
		check.Period = timeutils.Duration(time.Hour)
		check.HeartbeatSettings = models.HeartbeatSettings{GraceSeconds: ptrTo(600)}
	})

	env.beat(t, "up")
	env.goTo(env.at(5, 1, 9))
	env.evaluate(t)
	require.Empty(t, env.missed(t))
	require.Nil(t, env.live(t).ExpectedAt)
	requireSameTime(t, env.at(5, 1, 10), env.job(t, env.check.UID).ScheduledAt)

	env.goTo(env.at(5, 1, 10))
	env.evaluate(t)
	env.evaluate(t)
	require.Len(t, env.missed(t), 1)
	env.requireIncidents(t, 1, true)
	requireSameTime(t, env.at(5, 2, 10), env.job(t, env.check.UID).ScheduledAt)
}

// An inverted check: no signal is the good news, and a signal the bad one.
func TestHeartbeatDeadline_Inverted(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, func(check *models.Check) { check.Inverted = true })

	env.evaluate(t)
	env.goTo(env.at(5, 3, 45))
	env.evaluate(t)
	require.Len(t, env.missed(t), 1)
	require.Equal(t, int(models.ResultStatusUp), *env.missed(t)[0].Status)
	env.requireIncidents(t, 0, false)

	env.goTo(env.at(6, 3, 15))
	env.beat(t, "up")
	require.Equal(t, int(models.ResultStatusUp), *env.live(t).LastBeatStatus, "the status before inversion")
	env.requireIncidents(t, 1, true)
}

func TestHeartbeatDeadline_Maintenance(t *testing.T) {
	t.Parallel()

	base, ctx := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	window := models.NewMaintenanceWindow(
		env.org.UID, "upgrade", time.Now().Add(-time.Hour), ptrTo(time.Now().Add(time.Hour)))
	require.NoError(t, env.db.CreateMaintenanceWindow(ctx, window))
	require.NoError(t, env.db.SetMaintenanceWindowChecks(ctx, window.UID, []string{env.check.UID}, nil))

	env.evaluate(t)
	env.goTo(env.at(5, 3, 45))
	env.evaluate(t)
	require.Len(t, env.missed(t), 1)
	require.True(t, env.missed(t)[0].Maintenance)
	env.requireIncidents(t, 0, false)
}

// The evaluator stopped between the missed row and its incident. The job stays
// leased for 2 minutes, not for its period of 72 hours, and the next claim
// opens the incident without a second row.
func TestHeartbeatDeadline_CrashDuringTheEvaluation(t *testing.T) {
	t.Parallel()

	base, ctx := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)

	env.evaluate(t)
	env.goTo(env.at(5, 3, 45))
	env.makeDue(t, env.check)

	worker := env.evaluator.worker.Load().UID
	jobs, _, err := env.svc.CheckJobs.ClaimPassiveJobs(ctx, worker, 1)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.WithinDuration(t, time.Now().Add(2*time.Minute), *env.job(t, env.check.UID).LeaseExpiresAt, 10*time.Second)

	// What the transaction of the evaluation left behind.
	now, status := env.clock.Now(), int(models.ResultStatusDown)
	row := models.NewResult(env.org.UID, env.check.UID, models.ResultStatus(status), 0)
	row.PeriodStart, row.WorkerUID = now, &worker
	row.Output = models.JSONMap{"message": "Heartbeat missed", "evaluation": true, "deadlineAt": now.Format(time.RFC3339)}
	require.NoError(t, env.db.CreateResult(ctx, row))
	require.NoError(t, db.WithHeartbeatLock(ctx, env.db.DB(), env.check.UID,
		func(ctx context.Context, tx bun.Tx, _ *models.Check) error {
			return db.SetHeartbeatState(ctx, tx, env.check.UID, &models.HeartbeatState{ExpectedAt: ptrTo(env.at(6, 3, 15))})
		}))
	env.requireIncidents(t, 0, false)

	expired := time.Now().Add(-time.Second)
	_, err = env.db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("lease_expires_at = ?", expired).Where("check_uid = ?", env.check.UID).Exec(ctx)
	require.NoError(t, err)

	env.evaluate(t)
	env.requireIncidents(t, 1, true)
	require.Len(t, env.missed(t), 1)

	env.evaluate(t)
	env.requireIncidents(t, 1, true)
}

func TestHeartbeatDeadline_EditedOrDeletedSinceTheClaim(t *testing.T) {
	t.Parallel()

	base, ctx := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)
	worker := env.evaluator.worker.Load().UID

	claim := func() *models.CheckJob {
		env.makeDue(t, env.check)

		jobs, _, err := env.svc.CheckJobs.ClaimPassiveJobs(ctx, worker, 1)
		require.NoError(t, err)
		require.Len(t, jobs, 1)

		return jobs[0]
	}

	env.goTo(env.at(5, 3, 45))

	job := claim()
	require.NoError(t, env.db.UpdateCheck(ctx, env.check.UID, &models.CheckUpdate{Heartbeat: &models.HeartbeatUpdate{}}))
	require.NoError(t, env.evaluator.evaluate(ctx, job, worker))
	require.Empty(t, env.missed(t))
	require.Nil(t, env.job(t, env.check.UID).LeaseExpiresAt, "handed back for the next claim")

	job = claim()
	job.Check.HeartbeatSettings = weekdayBackup()
	_, err := env.db.DB().NewDelete().Model((*models.CheckJob)(nil)).Where("uid = ?", job.UID).Exec(ctx)
	require.NoError(t, err)
	_, err = env.db.DB().NewUpdate().Model((*models.Check)(nil)).
		Set("deleted_at = ?", time.Now()).Where("uid = ?", env.check.UID).Exec(ctx)
	require.NoError(t, err)

	hb, ok := env.evaluator.backend.(interface {
		EvaluateDeadline(ctx context.Context, job *models.CheckJob, workerUID string, now time.Time) error
	})
	require.True(t, ok)
	require.NoError(t, hb.EvaluateDeadline(ctx, job, worker, env.clock.Now()))
	require.Empty(t, env.missed(t))
}

// A check that stops being watched keeps recording its signals and awaits
// nothing; enabled again, it awaits the next occurrence from then.
func TestHeartbeatDeadline_DisabledThenEnabled(t *testing.T) {
	t.Parallel()

	base, ctx := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)
	env.evaluate(t)

	require.NoError(t, env.db.UpdateCheck(ctx, env.check.UID, &models.CheckUpdate{Enabled: ptrTo(false)}))
	require.Nil(t, env.live(t).ExpectedAt)

	env.goTo(env.at(5, 3, 15))
	env.beat(t, "up")
	requireSameTime(t, env.at(5, 3, 15), env.live(t).LastBeatAt)
	require.Nil(t, env.live(t).ExpectedAt)

	env.goTo(env.at(8, 12, 0))
	require.NoError(t, env.db.UpdateCheck(ctx, env.check.UID, &models.CheckUpdate{Enabled: ptrTo(true)}))
	env.evaluate(t)
	require.Empty(t, env.missed(t))
	requireSameTime(t, env.at(9, 3, 15), env.live(t).ExpectedAt)
}

// A late signal lands while the incident of the missed row is being opened.
func TestHeartbeatDeadline_SignalWhileTheIncidentOpens(t *testing.T) {
	t.Parallel()

	base, _ := newPassiveEvalEnv(t)
	env := newDeadlineEnv(t, base, nil)
	env.evaluate(t)

	env.goTo(env.at(5, 3, 46))
	env.beat(t, "up")

	// The missed row was written a minute earlier, before the signal.
	env.clock = clock.NewFake(env.at(5, 3, 45))
	env.evaluator.now = env.clock.Now

	require.NoError(t, db.WithHeartbeatLock(env.ctx, env.db.DB(), env.check.UID,
		func(ctx context.Context, tx bun.Tx, live *models.Check) error {
			live.ExpectedAt = ptrTo(env.at(5, 3, 15))

			return db.SetHeartbeatState(ctx, tx, live.UID, &live.HeartbeatState)
		}))

	env.evaluate(t)
	env.requireIncidents(t, 1, false)
}

// The regression of the long periods, with the real aggregation job: the raw
// rows of a 7-day heartbeat are gone after 24 hours.
func TestPassiveEvaluator_LongPeriodSurvivesTheRollup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		age  time.Duration
		want models.ResultStatus
	}{
		{"3 days old: still on time", 3 * 24 * time.Hour, models.ResultStatusUp},
		{"8 days old: overdue", 8 * 24 * time.Hour, models.ResultStatusDown},
	}

	for _, checkType := range []checkerdef.CheckType{checkerdef.CheckTypeHeartbeat, checkerdef.CheckTypeEmail} {
		for _, tt := range tests {
			t.Run(string(checkType)+" "+tt.name, func(t *testing.T) {
				t.Parallel()

				env, ctx := newPassiveEvalEnv(t)
				check, _ := env.passiveCheck(t, checkType)
				_, err := env.db.DB().NewUpdate().Model((*models.Check)(nil)).
					Set("period = ?", timeutils.Duration(7*24*time.Hour)).Where("uid = ?", check.UID).Exec(ctx)
				require.NoError(t, err)
				_, err = env.db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
					Set("period = ?", timeutils.Duration(7*24*time.Hour)).Where("check_uid = ?", check.UID).Exec(ctx)
				require.NoError(t, err)

				row := models.NewResult(env.org.UID, check.UID, models.ResultStatusUp, 0)
				row.PeriodStart = time.Now().Add(-tt.age)
				row.CreatedAt = row.PeriodStart
				require.NoError(t, db.SaveSignal(ctx, env.db.DB(), row, int(models.ResultStatusUp)))

				rollUp(t, env)

				signals, err := env.db.GetLastSignalForChecks(ctx, env.org.UID, []string{check.UID})
				require.NoError(t, err)
				require.Nil(t, signals[check.UID], "the raw row is gone")

				env.age(t, check, 30*24*time.Hour)
				_, _, err = env.evaluator(t, "jobs-node-a").RunOnce(ctx)
				require.NoError(t, err)

				rows := env.evaluations(t, check.UID)
				require.Len(t, rows, 1)
				require.Equal(t, int(tt.want), *rows[0].Status)
				require.NotEmpty(t, rows[0].Output["lastSignalAt"])
				require.NotContains(t, rows[0].Output, "lastSignalResultUid", "its row is gone")
			})
		}
	}
}

// withJobs gives the environment its job service: closing an incident queues
// notifications.
func (env *passiveEvalEnv) withJobs() {
	env.svc.Jobs = jobsvc.NewService(env.db.DB(), env.db, env.svc.EventNotifier, nil)
}

func rollUp(t *testing.T, env *passiveEvalEnv) {
	t.Helper()

	run, err := (&jobtypes.AggregationJobDefinition{}).CreateJobRun(nil)
	require.NoError(t, err)

	env.withJobs()
	require.NoError(t, run.Run(env.ctx, &jobdef.JobContext{
		DBService: env.db, Services: env.svc, Logger: slog.Default(), OrganizationUID: &env.org.UID,
	}))
}

// A signal received before the upgrade: the first evaluation records it.
func TestPassiveEvaluator_FillsTheLastSignal(t *testing.T) {
	t.Parallel()

	env, ctx := newPassiveEvalEnv(t)
	check, _ := env.passiveCheck(t, checkerdef.CheckTypeHeartbeat)
	signal := env.signal(t, check, models.ResultStatusUp, time.Now().Add(-5*time.Second))
	env.age(t, check, 24*time.Hour)

	_, _, err := env.evaluator(t, "jobs-node-a").RunOnce(ctx)
	require.NoError(t, err)

	live := env.check(t, check.UID)
	require.NotNil(t, live.LastBeatAt)
	require.WithinDuration(t, signal.PeriodStart, *live.LastBeatAt, time.Millisecond)
	require.Equal(t, int(models.ResultStatusUp), *live.LastBeatStatus)
}

// Without a cron or a grace time, a run limit replaces the 2 periods.
func TestPassiveEvaluator_RunLimitWithoutADeadline(t *testing.T) {
	t.Parallel()

	env, ctx := newPassiveEvalEnv(t)
	check, _ := env.passiveCheck(t, checkerdef.CheckTypeHeartbeat)
	require.NoError(t, env.db.UpdateCheck(ctx, check.UID, &models.CheckUpdate{
		Heartbeat: &models.HeartbeatUpdate{HeartbeatSettings: models.HeartbeatSettings{MaxRunSeconds: ptrTo(10)}},
	}))
	env.signal(t, check, models.ResultStatusRunning, time.Now().Add(-20*time.Second))
	env.age(t, check, 24*time.Hour)

	_, _, err := env.evaluator(t, "jobs-node-a").RunOnce(ctx)
	require.NoError(t, err)

	rows := env.evaluations(t, check.UID)
	require.Len(t, rows, 1)
	require.Equal(t, int(models.ResultStatusTimeout), *rows[0].Status)
}

// A run reported as too long by a deadline the check no longer has is a stale
// run again.
func TestLastPassiveSignal_AReportedRunIsStillARun(t *testing.T) {
	t.Parallel()

	env, ctx := newPassiveEvalEnv(t)
	check, _ := env.passiveCheck(t, checkerdef.CheckTypeHeartbeat)
	require.NoError(t, db.FillLastSignal(
		ctx, env.db.DB(), check.UID, time.Now().Add(-time.Hour), int(models.ResultStatusTimeout)))
	env.age(t, check, 24*time.Hour)

	_, _, err := env.evaluator(t, "jobs-node-a").RunOnce(ctx)
	require.NoError(t, err)

	rows := env.evaluations(t, check.UID)
	require.Len(t, rows, 1)
	require.Equal(t, "Run started but never completed", rows[0].Output["message"])
}

// The signal and the evaluation of the deadline at the same time. Whatever the
// order, a signal in time leaves no missed row.
func TestHeartbeatDeadline_ConcurrentSignal(t *testing.T) {
	t.Parallel()

	env, _ := newPassiveEvalEnv(t)
	raceSignalAndEvaluation(t, env)
}

// Port 15941 is unused by every other embedded-Postgres test in the repo.
func TestHeartbeatDeadline_ConcurrentSignal_Postgres(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	dbSvc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: 15941, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = dbSvc.Close() })

	if initErr := dbSvc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	raceSignalAndEvaluation(t, newPassiveEvalEnvOn(t, dbSvc))
}

// raceSignalAndEvaluation runs both at once, for 20 occurrences. The signal is
// timed one second before the deadline, and the evaluation at the deadline.
func raceSignalAndEvaluation(t *testing.T, base *passiveEvalEnv) {
	t.Helper()

	env := newDeadlineEnv(t, base, func(check *models.Check) {
		check.CronExpression = ptrTo("0 * * * *")
		check.MaxRunSeconds = nil
	})
	env.evaluate(t)

	for hour := 1; hour <= 20; hour++ {
		deadline := env.at(5, hour, 30)
		env.goTo(deadline.Add(-time.Second))
		env.evaluator.now = func() time.Time { return deadline }
		env.makeDue(t, env.check)

		var group sync.WaitGroup

		group.Add(2)

		go func() {
			defer group.Done()

			if err := env.beats.ReceiveHeartbeat(env.ctx, env.org.Slug, *env.check.Slug, "secret-token",
				"up", "", 0, "test", "", "POST", nil); err != nil {
				t.Errorf("beat: %v", err)
			}
		}()

		go func() {
			defer group.Done()

			if _, _, err := env.evaluator.RunOnce(env.ctx); err != nil {
				t.Errorf("evaluation: %v", err)
			}
		}()

		group.Wait()

		live := env.live(t)
		requireSameTime(t, env.at(5, hour+1, 0), live.ExpectedAt)

		// The evaluation may have come first, with its own clock a second later.
		// Then its row is there before the signal, never after it.
		for _, row := range env.missed(t) {
			raw, _ := row.Output["expectedAt"].(string)
			expected, err := time.Parse(time.RFC3339, raw)
			require.NoError(t, err)
			require.False(t, answeredBy(t, env, expected), "a missed row for an occurrence that was met")
		}
	}
}

// answeredBy tells whether a signal was recorded as the answer to an
// occurrence.
func answeredBy(t *testing.T, env *deadlineEnv, occurrence time.Time) bool {
	t.Helper()

	var rows []*models.Result
	require.NoError(t, env.db.DB().NewSelect().Model(&rows).
		Where("check_uid = ?", env.check.UID).Where("worker_uid IS NULL").Scan(env.ctx))

	for _, row := range rows {
		raw, _ := row.Output["expectedAt"].(string)
		if at, err := time.Parse(time.RFC3339, raw); err == nil && at.Equal(occurrence) {
			return true
		}
	}

	return false
}
