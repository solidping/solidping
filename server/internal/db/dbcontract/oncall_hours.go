package dbcontract

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

const onCallDayStart = "09:00"

// runOnCallHours checks the hours of a schedule and the one that takes over: what
// is written is read back, a cleared list is SQL NULL, and the constraints hold.
func runOnCallHours(t *testing.T, fix *fixture) {
	t.Helper()

	nights := newHoursSchedule(t, fix, "hours-nights", nil, nil)
	hours := models.ActiveHours{{Days: []int{0, 4}, From: onCallDayStart, To: "18:00"}}
	office := newHoursSchedule(t, fix, "hours-office", hours, &nights.UID)

	checkOnCallHoursStored(t, fix, nights, office, hours)
	checkOnCallHoursConstraints(t, fix, nights, office)
}

func newHoursSchedule(
	t *testing.T, fix *fixture, name string, hours models.ActiveHours, next *string,
) *models.OnCallSchedule {
	t.Helper()

	schedule := models.NewOnCallSchedule(fix.org.UID, name, "Europe/Paris", models.RotationTypeDaily)
	schedule.HandoffTime = onCallDayStart
	schedule.ActiveHours, schedule.OffHoursScheduleUID = hours, next
	require.NoError(t, fix.svc.CreateOnCallSchedule(t.Context(), schedule))

	return schedule
}

func getHoursSchedule(t *testing.T, fix *fixture, uid string) *models.OnCallSchedule {
	t.Helper()

	schedule, err := fix.svc.GetOnCallSchedule(t.Context(), fix.org.UID, uid)
	require.NoError(t, err)

	return schedule
}

func checkOnCallHoursStored(
	t *testing.T, fix *fixture, nights, office *models.OnCallSchedule, hours models.ActiveHours,
) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	get := func(uid string) *models.OnCallSchedule { return getHoursSchedule(t, fix, uid) }

	isNull := func(uid string) bool {
		count, err := svc.DB().NewSelect().TableExpr("on_call_schedules").
			Where("uid = ?", uid).Where("active_hours IS NULL").Count(ctx)
		must.NoError(err)

		return count == 1
	}

	must.Nil(get(nights.UID).ActiveHours)
	must.True(isNull(nights.UID), "a schedule without hours stores SQL NULL, not the JSON value")

	got := get(office.UID)
	must.Equal(hours, got.ActiveHours)
	must.Equal(nights.UID, *got.OffHoursScheduleUID)

	// Cleared, then set again by an update.
	must.NoError(svc.UpdateOnCallSchedule(ctx, office.UID, &models.OnCallScheduleUpdate{
		ClearActiveHours: true, ClearOffHoursScheduleUID: true,
	}))
	must.Nil(get(office.UID).ActiveHours)
	must.Nil(get(office.UID).OffHoursScheduleUID)
	must.True(isNull(office.UID))

	hours[0].To = "17:00"
	update := &models.OnCallScheduleUpdate{ActiveHours: hours, OffHoursScheduleUID: &nights.UID}
	must.NoError(svc.UpdateOnCallSchedule(ctx, office.UID, update))
	must.Equal(hours, get(office.UID).ActiveHours)
	must.Equal(nights.UID, *get(office.UID).OffHoursScheduleUID)
}

func checkOnCallHoursConstraints(t *testing.T, fix *fixture, nights, office *models.OnCallSchedule) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	must.Error(svc.UpdateOnCallSchedule(ctx, nights.UID, &models.OnCallScheduleUpdate{OffHoursScheduleUID: &office.UID}),
		"a next schedule needs hours")
	must.Error(svc.UpdateOnCallSchedule(ctx, office.UID, &models.OnCallScheduleUpdate{OffHoursScheduleUID: &office.UID}),
		"a schedule does not follow itself")
	must.Error(svc.UpdateOnCallSchedule(ctx, office.UID, &models.OnCallScheduleUpdate{ClearActiveHours: true}),
		"the hours are not cleared alone")

	for _, value := range []string{"null", "{}"} {
		_, err := svc.DB().NewUpdate().TableExpr("on_call_schedules").
			Set("active_hours = ?", value).Where("uid = ?", nights.UID).Exec(ctx)
		must.Error(err, value)
	}

	// Control: the same statement takes a list.
	_, err := svc.DB().NewUpdate().TableExpr("on_call_schedules").
		Set("active_hours = ?", "[]").Where("uid = ?", nights.UID).Exec(ctx)
	must.NoError(err)

	// A schedule that is really deleted is forgotten by the ones it followed.
	_, err = svc.DB().NewDelete().TableExpr("on_call_schedules").Where("uid = ?", nights.UID).Exec(ctx)
	must.NoError(err)
	must.Nil(getHoursSchedule(t, fix, office.UID).OffHoursScheduleUID)
}
