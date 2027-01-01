package heartbeatschedule_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeatschedule"
	"github.com/fclairamb/solidping/server/internal/utils/timeutils"
)

// everyHour is a cron with a run limit, or without one when it is nil.
func everyHour(t *testing.T, maxRun *int) *heartbeatschedule.Schedule {
	t.Helper()

	return schedule(t, &models.Check{
		Period: timeutils.Duration(time.Hour), CreatedAt: at(t, 1, 0, 0),
		HeartbeatSettings: models.HeartbeatSettings{
			CronExpression: ptr("0 * * * *"), CronTimezone: ptr("Europe/Paris"),
			GraceSeconds: ptr(600), MaxRunSeconds: maxRun,
		},
	})
}

func beatState(expected, beat *time.Time, status models.ResultStatus) models.HeartbeatState {
	state := models.HeartbeatState{ExpectedAt: expected, LastBeatAt: beat}
	if beat != nil {
		state.LastBeatStatus = ptr(int(status))
	}

	return state
}

// A signal recorded after the evaluation leads to the state it would have led
// to before it, whenever the signal came before the deadline.
func TestRetract_SameStateWhicheverIsRecordedFirst(t *testing.T) {
	t.Parallel()

	sub := 300 * time.Millisecond
	tests := []struct {
		name   string
		sched  *heartbeatschedule.Schedule
		before models.HeartbeatState
		now    time.Time
		signal time.Time
		status models.ResultStatus
		wrong  bool
	}{
		{
			"cron, in time", weekdays(t, nil), beatState(ptr(at(t, 5, 3, 15)), ptr(at(t, 4, 3, 15)), up),
			at(t, 5, 3, 45), at(t, 5, 3, 44), up, true,
		},
		{
			"cron, first signal ever", weekdays(t, nil), beatState(ptr(at(t, 5, 3, 15)), nil, up),
			at(t, 5, 3, 45), at(t, 5, 3, 44), down, true,
		},
		{
			"cron, late", weekdays(t, nil), beatState(ptr(at(t, 5, 3, 15)), ptr(at(t, 4, 3, 15)), up),
			at(t, 5, 3, 46), at(t, 5, 3, 45), up, false,
		},
		{
			"cron, too early for the occurrence", weekdays(t, nil),
			beatState(ptr(at(t, 5, 3, 15)), ptr(at(t, 4, 3, 15)), up), at(t, 5, 3, 45), at(t, 5, 3, 0), up, false,
		},
		{
			"cron, older than the last signal", weekdays(t, nil),
			beatState(ptr(at(t, 5, 3, 15)), ptr(at(t, 4, 3, 15)), up), at(t, 5, 3, 45), at(t, 4, 3, 10), up, false,
		},
		{
			"period, in time to the millisecond", hourly(t), beatState(nil, ptr(at(t, 4, 3, 0).Add(sub)), up),
			at(t, 4, 4, 10).Add(sub), at(t, 4, 4, 10).Add(sub / 2), up, true,
		},
		{
			"period, late by a millisecond", hourly(t), beatState(nil, ptr(at(t, 4, 3, 0).Add(sub)), up),
			at(t, 4, 4, 10).Add(2 * sub), at(t, 4, 4, 10).Add(sub + time.Millisecond), up, false,
		},
		{
			"run limit, in time", weekdays(t, ptr(3600)), beatState(ptr(at(t, 6, 3, 15)), ptr(at(t, 5, 3, 15)), running),
			at(t, 5, 4, 15), at(t, 5, 4, 14), up, true,
		},
		{
			"run limit, an occurrence between the signal and the limit", everyHour(t, ptr(3600)),
			beatState(ptr(at(t, 5, 4, 0)), ptr(at(t, 5, 3, 1)), running),
			at(t, 5, 4, 1), at(t, 5, 3, 59), up, true,
		},
		{
			"run started early, no limit of its own", everyHour(t, nil),
			beatState(ptr(at(t, 5, 4, 0)), ptr(at(t, 5, 2, 58)), running),
			at(t, 5, 4, 10), at(t, 5, 4, 9), up, true,
		},
		{
			"run restarted", weekdays(t, ptr(3600)), beatState(ptr(at(t, 6, 3, 15)), ptr(at(t, 5, 3, 15)), running),
			at(t, 5, 4, 15), at(t, 5, 4, 14), running, true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)

			evaluation, err := tt.sched.Evaluate(tt.before, nil, tt.now)
			r.NoError(err)
			r.NotNil(evaluation.Overdue)

			missed := &models.Result{
				PeriodStart: tt.now, Output: tt.sched.Output(evaluation.Overdue, &tt.before),
			}

			retraction := tt.sched.Retract(evaluation.State, missed, tt.signal, tt.status)
			if !tt.wrong {
				r.Nil(retraction)

				return
			}

			r.NotNil(retraction)
			r.NotNil(retraction.State)

			first, answered := tt.sched.Signal(tt.before, tt.signal, tt.status)
			r.Equal(first.LastBeatStatus, retraction.State.LastBeatStatus)
			sameTime(t, *first.LastBeatAt, retraction.State.LastBeatAt)

			if first.ExpectedAt == nil {
				r.Nil(retraction.State.ExpectedAt)
			} else {
				sameTime(t, *first.ExpectedAt, retraction.State.ExpectedAt)
			}

			if answered == nil {
				r.Nil(retraction.Answered)
			} else {
				sameTime(t, *answered, retraction.Answered)
			}
		})
	}
}

// What moved the check since the evaluation is kept: only the row goes.
func TestRetract_KeepsWhatMovedSince(t *testing.T) {
	t.Parallel()

	sched := weekdays(t, nil)
	before := beatState(ptr(at(t, 5, 3, 15)), ptr(at(t, 4, 3, 15)), up)

	evaluation, err := sched.Evaluate(before, nil, at(t, 5, 3, 45))
	require.NoError(t, err)

	missed := &models.Result{PeriodStart: at(t, 5, 3, 45), Output: sched.Output(evaluation.Overdue, &before)}

	later := beatState(ptr(at(t, 7, 3, 15)), ptr(at(t, 6, 3, 15)), up)
	retraction := sched.Retract(later, missed, at(t, 5, 3, 44), up)
	require.NotNil(t, retraction)
	require.Nil(t, retraction.State)

	// Another schedule wrote the row.
	require.Nil(t, everyHour(t, nil).Retract(later, missed, at(t, 5, 3, 44), up))

	for _, key := range []string{heartbeatschedule.KeyExpectedAt, heartbeatschedule.KeyDeadlineAt} {
		broken := *missed
		broken.Output = models.JSONMap{key: "not a time", heartbeatschedule.KeyLastSignalAt: "neither"}
		require.Nil(t, sched.Retract(later, &broken, at(t, 5, 3, 44), up))
	}
}

func TestSignalSince(t *testing.T) {
	t.Parallel()

	known := at(t, 5, 3, 15)
	linked := &models.Result{Output: models.JSONMap{heartbeatschedule.KeyLastSignalResultUID: "a"}}
	rolledUp := &models.Result{Output: models.JSONMap{heartbeatschedule.KeyLastSignalAt: known.Format(time.RFC3339)}}
	signal := &models.Result{UID: "a"}

	require.False(t, heartbeatschedule.SignalSince(linked, nil, &known))
	require.False(t, heartbeatschedule.SignalSince(linked, signal, &known))
	require.True(t, heartbeatschedule.SignalSince(linked, &models.Result{UID: "b"}, &known))
	require.False(t, heartbeatschedule.SignalSince(rolledUp, signal, &known))
	require.True(t, heartbeatschedule.SignalSince(rolledUp, signal, ptr(known.Add(time.Hour))))
	require.True(t, heartbeatschedule.SignalSince(rolledUp, signal, ptr(known.Add(time.Millisecond))))
	require.True(t, heartbeatschedule.SignalSince(&models.Result{}, signal, &known))
	require.False(t, heartbeatschedule.SignalSince(&models.Result{}, signal, nil))
}
