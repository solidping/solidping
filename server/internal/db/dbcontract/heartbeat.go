package dbcontract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errDecide = errors.New("decide failed")

// runHeartbeatState checks the settings and the live state of a heartbeat
// (spec 2027-01-01-07).
func runHeartbeatState(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	org := models.NewOrganization("heartbeat-state-org", "Heartbeat State Org")
	must.NoError(svc.CreateOrganization(ctx, org))

	check := models.NewCheck(org.UID, "nightly", "heartbeat")
	must.NoError(svc.CreateCheck(ctx, check))

	live := func() *models.Check {
		stored, err := svc.GetCheck(ctx, org.UID, check.UID)
		must.NoError(err)

		return stored
	}
	must.False(live().HeartbeatByDeadline())

	cron, zone, grace, maxRun := "15 3 * * 1-5", "Europe/Paris", 1800, 3600
	settings := models.HeartbeatSettings{
		CronExpression: &cron, CronTimezone: &zone, GraceSeconds: &grace, MaxRunSeconds: &maxRun,
	}
	expectedAt := time.Now().Add(time.Hour).Truncate(time.Microsecond)
	must.NoError(svc.UpdateCheck(ctx, check.UID, &models.CheckUpdate{Heartbeat: &models.HeartbeatUpdate{
		HeartbeatSettings: settings, ExpectedAt: &expectedAt, Reschedule: true,
	}}))

	stored := live()
	must.True(stored.Equal(&settings))
	must.True(expectedAt.Equal(*stored.ExpectedAt))

	// Without Reschedule the awaited occurrence stays, and so does it when
	// enabled is written with the value it has.
	enabled := true
	must.NoError(svc.UpdateCheck(ctx, check.UID, &models.CheckUpdate{
		Enabled: &enabled, Heartbeat: &models.HeartbeatUpdate{HeartbeatSettings: settings},
	}))
	must.NotNil(live().ExpectedAt)

	enabled = false
	must.NoError(svc.UpdateCheck(ctx, check.UID, &models.CheckUpdate{Enabled: &enabled}))
	must.Nil(live().ExpectedAt)

	runHeartbeatSignals(t, svc, live)
	runHeartbeatLock(t, svc, check.UID)
}

func runHeartbeatSignals(t *testing.T, svc db.Service, live func() *models.Check) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	check := live()
	signalAt := time.Now().Truncate(time.Microsecond)

	must.NoError(db.FillLastSignal(ctx, svc.DB(), check.UID, signalAt.Add(-time.Hour), int(models.ResultStatusUp)))
	must.NoError(db.FillLastSignal(ctx, svc.DB(), check.UID, signalAt, int(models.ResultStatusDown)))
	must.True(signalAt.Add(-time.Hour).Equal(*live().LastBeatAt), "a recorded signal is never replaced")

	for _, offset := range []time.Duration{0, -time.Minute} {
		row := models.NewResult(check.OrganizationUID, check.UID, models.ResultStatusDown, 0)
		row.PeriodStart = signalAt.Add(offset)
		must.NoError(db.SaveSignal(ctx, svc.DB(), row, int(models.ResultStatusUp)))
	}

	must.True(signalAt.Equal(*live().LastBeatAt), "an older signal never moves it back")
	must.Equal(int(models.ResultStatusUp), *live().LastBeatStatus)
}

func runHeartbeatLock(t *testing.T, svc db.Service, checkUID string) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	now := time.Now().Truncate(time.Microsecond)

	job := func() *models.CheckJob {
		jobs, err := svc.ListCheckJobsByCheckUID(ctx, checkUID)
		must.NoError(err)
		must.Len(jobs, 1)

		return jobs[0]
	}
	setJob := func(scheduledAt time.Time, lease *time.Time) {
		_, err := svc.DB().NewUpdate().Model((*models.CheckJob)(nil)).
			Set("scheduled_at = ?", scheduledAt).Set("lease_expires_at = ?", lease).
			Where("check_uid = ?", checkUID).Exec(ctx)
		must.NoError(err)
	}
	bring := func(dueAt time.Time) {
		must.NoError(db.WithHeartbeatLock(ctx, svc.DB(), checkUID,
			func(ctx context.Context, tx bun.Tx, _ *models.Check) error {
				return db.BringPassiveJobForward(ctx, tx, checkUID, dueAt, now)
			}))
	}

	enabled := true
	must.NoError(svc.UpdateCheck(ctx, checkUID, &models.CheckUpdate{Enabled: &enabled}))

	setJob(now.Add(time.Hour), nil)
	bring(now.Add(2 * time.Hour))
	must.True(now.Add(time.Hour).Equal(*job().ScheduledAt), "never later")
	bring(now.Add(time.Minute))
	must.True(now.Add(time.Minute).Equal(*job().ScheduledAt))
	must.Nil(job().RunRequestedAt)

	lease := now.Add(time.Minute)
	setJob(now, &lease)
	bring(now.Add(time.Second))
	must.True(now.Equal(*job().ScheduledAt), "the job is held")
	must.True(now.Add(time.Second).Equal(*job().RunRequestedAt))

	// The state is not written when the decision fails.
	err := db.WithHeartbeatLock(ctx, svc.DB(), checkUID,
		func(ctx context.Context, tx bun.Tx, _ *models.Check) error {
			must.NoError(db.SetHeartbeatState(ctx, tx, checkUID, &models.HeartbeatState{}))

			return errDecide
		})
	must.ErrorIs(err, errDecide)

	must.NoError(svc.DeleteCheck(ctx, checkUID))
	must.NoError(db.WithHeartbeatLock(ctx, svc.DB(), checkUID,
		func(_ context.Context, _ bun.Tx, live *models.Check) error {
			must.Nil(live, "deleted")

			return nil
		}))
}
