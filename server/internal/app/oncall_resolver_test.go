package app

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/oncallschedules"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// Only a failed lookup is worth a retry of the escalation step: "nobody is on
// call" is an answer.
func TestOnCallResolver_MarksFailedLookupsRetryable(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	t.Cleanup(func() { _ = dbSvc.Close() })
	r.NoError(dbSvc.Initialize(ctx))

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	schedule := models.NewOnCallSchedule(org.UID, "Rota", "UTC", models.RotationTypeDaily)
	schedule.HandoffTime = "09:00"
	schedule.StartAt = time.Now()
	r.NoError(dbSvc.CreateOnCallSchedule(ctx, schedule))

	resolve := newOnCallResolver()
	jctx := &jobdef.JobContext{DBService: dbSvc}
	later := time.Now().Add(time.Hour)

	_, err = resolve(ctx, jctx, uuid.NewString(), later)
	r.ErrorIs(err, oncallschedules.ErrScheduleNotFound)
	r.False(jobdef.IsRetryable(err))

	_, err = resolve(ctx, jctx, schedule.UID, later)
	r.ErrorIs(err, oncallschedules.ErrScheduleHasNoUsers)
	r.False(jobdef.IsRetryable(err))

	user := models.NewUser("ana@acme.test")
	r.NoError(dbSvc.CreateUser(ctx, user))
	r.NoError(dbSvc.ReplaceOnCallScheduleUsers(ctx, schedule.UID, []string{user.UID}))

	got, err := resolve(ctx, jctx, schedule.UID, later)
	r.NoError(err)
	r.Equal(user.UID, got.UID)

	_, err = dbSvc.DB().NewUpdate().Model((*models.OnCallSchedule)(nil)).
		Set("timezone = ?", "Mars/Olympus").Where("uid = ?", schedule.UID).Exec(ctx)
	r.NoError(err)

	_, err = resolve(ctx, jctx, schedule.UID, later)
	r.ErrorIs(err, oncallschedules.ErrInvalidTimezone)
	r.False(jobdef.IsRetryable(err))

	r.NoError(dbSvc.Close())

	_, err = resolve(ctx, jctx, schedule.UID, later)
	r.Error(err)
	r.True(jobdef.IsRetryable(err))
}
