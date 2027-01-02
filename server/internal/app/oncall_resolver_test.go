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
	"github.com/fclairamb/solidping/server/internal/oncall"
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

	resolve := newOnCallResolver(oncallschedules.NewService(dbSvc))
	later := time.Now().Add(time.Hour)

	_, err = resolve(ctx, uuid.NewString(), later)
	r.ErrorIs(err, oncallschedules.ErrScheduleNotFound)
	r.False(jobdef.IsRetryable(err))

	_, err = resolve(ctx, schedule.UID, later)
	r.ErrorIs(err, oncallschedules.ErrScheduleHasNoUsers)
	r.False(jobdef.IsRetryable(err))

	user := models.NewUser("ana@acme.test")
	r.NoError(dbSvc.CreateUser(ctx, user))
	r.NoError(dbSvc.ReplaceOnCallScheduleUsers(ctx, schedule.UID, []string{user.UID}))

	got, err := resolve(ctx, schedule.UID, later)
	r.NoError(err)
	r.Equal(user.UID, got.UID)

	// Closed by its hours: an answer too, with the opening to wait for.
	tomorrow := (int(later.UTC().Weekday())+6)%7 + 1
	hours := models.ActiveHours{{Days: []int{tomorrow % 7}, From: "09:00", To: "18:00"}}
	r.NoError(dbSvc.UpdateOnCallSchedule(ctx, schedule.UID, &models.OnCallScheduleUpdate{ActiveHours: hours}))

	_, err = resolve(ctx, schedule.UID, later)

	var outside *oncall.OutsideHoursError

	r.ErrorAs(err, &outside)
	r.True(outside.NextActiveAt.After(later))
	r.False(jobdef.IsRetryable(err))

	_, err = dbSvc.DB().NewUpdate().Model((*models.OnCallSchedule)(nil)).
		Set("timezone = ?", "Mars/Olympus").Where("uid = ?", schedule.UID).Exec(ctx)
	r.NoError(err)

	_, err = resolve(ctx, schedule.UID, later)
	r.ErrorIs(err, oncallschedules.ErrInvalidTimezone)
	r.False(jobdef.IsRetryable(err))

	r.NoError(dbSvc.Close())

	_, err = resolve(ctx, schedule.UID, later)
	r.Error(err)
	r.True(jobdef.IsRetryable(err))
}
