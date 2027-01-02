package heartbeatschedule_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeatschedule"
	"github.com/fclairamb/solidping/server/internal/utils/timeutils"
)

const (
	up      = models.ResultStatusUp
	down    = models.ResultStatusDown
	running = models.ResultStatusRunning
	timeout = models.ResultStatusTimeout

	grace = 30 * time.Minute
)

func paris(t *testing.T) *time.Location {
	t.Helper()

	loc, err := heartbeatschedule.LoadTimezone("Europe/Paris")
	require.NoError(t, err)

	return loc
}

// at is an instant of January 2027, in Paris. The 4th is a Monday.
func at(t *testing.T, day, hour, minute int) time.Time {
	t.Helper()

	return time.Date(2027, time.January, day, hour, minute, 0, 0, paris(t))
}

func ptr[T any](value T) *T { return &value }

func weekdays(t *testing.T, maxRun *int) *heartbeatschedule.Schedule {
	t.Helper()

	return schedule(t, &models.Check{
		Period:    timeutils.Duration(72 * time.Hour),
		CreatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		HeartbeatSettings: models.HeartbeatSettings{
			CronExpression: ptr("15 3 * * 1-5"), CronTimezone: ptr("Europe/Paris"),
			GraceSeconds: ptr(int(grace.Seconds())), MaxRunSeconds: maxRun,
		},
	})
}

func hourly(t *testing.T) *heartbeatschedule.Schedule {
	t.Helper()

	return schedule(t, &models.Check{
		Period: timeutils.Duration(time.Hour), CreatedAt: at(t, 4, 0, 0),
		HeartbeatSettings: models.HeartbeatSettings{GraceSeconds: ptr(600)},
	})
}

func schedule(t *testing.T, check *models.Check) *heartbeatschedule.Schedule {
	t.Helper()

	sched, err := heartbeatschedule.For(check)
	require.NoError(t, err)

	return sched
}

func sameTime(t *testing.T, want time.Time, got *time.Time) {
	t.Helper()

	require.NotNil(t, got)
	require.True(t, want.Equal(*got), "want %s, got %s", want, got)
}

func TestLoadTimezone_RefusesWhatIsNotAnIANAName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"", "Local", "Mars/Olympus"} {
		_, err := heartbeatschedule.LoadTimezone(name)
		require.ErrorIs(t, err, heartbeatschedule.ErrUnknownTimezone, name)
	}
}

func TestFor_RefusesABrokenStoredSchedule(t *testing.T) {
	t.Parallel()

	for _, settings := range []models.HeartbeatSettings{
		{CronExpression: ptr("nope"), CronTimezone: ptr("UTC")},
		{CronExpression: ptr("@daily"), CronTimezone: ptr("Mars/Olympus")},
	} {
		_, err := heartbeatschedule.For(&models.Check{HeartbeatSettings: settings})
		require.Error(t, err)
	}
}

// The week of the spec: the job runs from Monday to Friday and fails to start
// on Tuesday. One missed occurrence, and nothing during the weekend.
func TestEvaluate_TheWeekOfTheSpec(t *testing.T) {
	t.Parallel()

	sched := weekdays(t, nil)
	state := models.HeartbeatState{ExpectedAt: ptr(at(t, 4, 3, 15))}

	var missed []time.Time

	for now := at(t, 4, 0, 0); now.Before(at(t, 11, 3, 0)); now = now.Add(time.Minute) {
		if weekday := now.Weekday(); now.Hour() == 3 && now.Minute() == 16 &&
			weekday != time.Saturday && weekday != time.Sunday && weekday != time.Tuesday {
			var answered *time.Time

			state, answered = sched.Signal(state, now, up)
			sameTime(t, now.Add(-time.Minute), answered)
		}

		evaluation, err := sched.Evaluate(state, nil, now)
		require.NoError(t, err)

		if evaluation.Overdue != nil {
			sameTime(t, now, &evaluation.Overdue.DeadlineAt)
			require.Equal(t, down, evaluation.Overdue.Status)
			missed = append(missed, *evaluation.Overdue.ExpectedAt)
		}

		state = evaluation.State
	}

	require.Len(t, missed, 1)
	sameTime(t, at(t, 5, 3, 15), &missed[0])
}

func TestSignal_Cron(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		signalAt     time.Time
		status       models.ResultStatus
		wantAnswered bool
		wantExpected time.Time
	}{
		{"on time", at(t, 5, 3, 15), up, true, at(t, 6, 3, 15)},
		{"during the grace", at(t, 5, 3, 44), up, true, at(t, 6, 3, 15)},
		{"early by 5 minutes", at(t, 5, 3, 10), up, true, at(t, 6, 3, 15)},
		{"too early", at(t, 5, 3, 9), up, false, at(t, 5, 3, 15)},
		{"a failure answers", at(t, 5, 3, 16), down, true, at(t, 6, 3, 15)},
		{"a start answers", at(t, 5, 3, 16), running, true, at(t, 6, 3, 15)},
		{"after a stop, the last occurrence is the one answered", at(t, 7, 3, 20), up, true, at(t, 8, 3, 15)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			state, answered := weekdays(t, nil).Signal(
				models.HeartbeatState{ExpectedAt: ptr(at(t, 5, 3, 15))}, tt.signalAt, tt.status)

			require.Equal(t, tt.wantAnswered, answered != nil)
			sameTime(t, tt.wantExpected, state.ExpectedAt)
			sameTime(t, tt.signalAt, state.LastBeatAt)
			require.Equal(t, int(tt.status), *state.LastBeatStatus)
		})
	}
}

// 10 % of a gap of 10 minutes is 1 minute, which is less than 5.
func TestSignal_EarlyWindowFollowsAShortGap(t *testing.T) {
	t.Parallel()

	sched := schedule(t, &models.Check{HeartbeatSettings: models.HeartbeatSettings{
		CronExpression: ptr("*/10 * * * *"), CronTimezone: ptr("UTC"),
	}})
	expected := time.Date(2027, 1, 4, 10, 10, 0, 0, time.UTC)

	_, answered := sched.Signal(models.HeartbeatState{ExpectedAt: &expected}, expected.Add(-61*time.Second), up)
	require.Nil(t, answered)

	_, answered = sched.Signal(models.HeartbeatState{ExpectedAt: &expected}, expected.Add(-time.Minute), up)
	sameTime(t, expected, answered)
}

func TestSignal_LateDuplicateAndOld(t *testing.T) {
	t.Parallel()

	sched := weekdays(t, nil)
	// Tuesday was missed: Wednesday is awaited.
	state := models.HeartbeatState{ExpectedAt: ptr(at(t, 6, 3, 15))}

	state, answered := sched.Signal(state, at(t, 5, 5, 0), up)
	require.Nil(t, answered)
	sameTime(t, at(t, 6, 3, 15), state.ExpectedAt)

	state, _ = sched.Signal(state, at(t, 6, 3, 15), up)
	state, answered = sched.Signal(state, at(t, 6, 3, 16), up)
	require.Nil(t, answered, "a duplicate answers nothing")
	sameTime(t, at(t, 7, 3, 15), state.ExpectedAt)

	old, answered := sched.Signal(state, at(t, 6, 3, 0), down)
	require.Nil(t, answered)
	require.Equal(t, state, old, "a signal older than the last one changes nothing")
}

func TestSignal_FirstSignalWithoutAnAwaitedOccurrence(t *testing.T) {
	t.Parallel()

	state, _ := weekdays(t, nil).Signal(models.HeartbeatState{}, at(t, 5, 12, 0), up)
	sameTime(t, at(t, 6, 3, 15), state.ExpectedAt)

	state, answered := hourly(t).Signal(models.HeartbeatState{}, at(t, 5, 12, 0), up)
	require.Nil(t, answered)
	require.Nil(t, state.ExpectedAt, "a period has no awaited occurrence")
}

func TestRun_CoversTheOccurrencesItSpans(t *testing.T) {
	t.Parallel()

	sched := schedule(t, &models.Check{
		CreatedAt: at(t, 1, 0, 0),
		HeartbeatSettings: models.HeartbeatSettings{
			CronExpression: ptr("0 * * * *"), CronTimezone: ptr("Europe/Paris"),
			GraceSeconds: ptr(600), MaxRunSeconds: ptr(4 * 3600),
		},
	})

	state, answered := sched.Signal(models.HeartbeatState{ExpectedAt: ptr(at(t, 4, 10, 0))}, at(t, 4, 10, 1), running)
	sameTime(t, at(t, 4, 10, 0), answered)
	sameTime(t, at(t, 4, 10, 1), heartbeatschedule.RunStartedAt(&state))

	evaluation, err := sched.Evaluate(state, nil, at(t, 4, 12, 30))
	require.NoError(t, err)
	require.Nil(t, evaluation.Overdue)
	sameTime(t, at(t, 4, 14, 1), &evaluation.DueAt)

	state, answered = sched.Signal(state, at(t, 4, 12, 40), up)
	sameTime(t, at(t, 4, 10, 0), answered)
	sameTime(t, at(t, 4, 13, 0), state.ExpectedAt)
	require.Nil(t, heartbeatschedule.RunStartedAt(&state))
}

func TestRun_EndsBeforeTheNextOccurrence(t *testing.T) {
	t.Parallel()

	sched := weekdays(t, ptr(3600))

	state, _ := sched.Signal(models.HeartbeatState{ExpectedAt: ptr(at(t, 5, 3, 15))}, at(t, 5, 3, 16), running)
	state, answered := sched.Signal(state, at(t, 5, 3, 50), up)
	sameTime(t, at(t, 5, 3, 15), answered)
	sameTime(t, at(t, 6, 3, 15), state.ExpectedAt)

	// Started by hand in the afternoon: no occurrence is answered by its end.
	state, answered = sched.Signal(state, at(t, 5, 15, 0), running)
	require.Nil(t, answered)
	_, answered = sched.Signal(state, at(t, 5, 15, 10), up)
	require.Nil(t, answered)
}

func TestRun_TooLong(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		sched        *heartbeatschedule.Schedule
		state        models.HeartbeatState
		wantDeadline time.Time
		wantNext     time.Time
	}{
		{
			"the limit of the check", weekdays(t, ptr(3600)),
			models.HeartbeatState{ExpectedAt: ptr(at(t, 5, 3, 15))},
			at(t, 5, 4, 16), at(t, 6, 3, 15),
		},
		{
			"without a limit: the next occurrence plus the grace", weekdays(t, nil),
			models.HeartbeatState{ExpectedAt: ptr(at(t, 5, 3, 15))},
			at(t, 6, 3, 45), at(t, 7, 3, 15),
		},
		{
			"without a cron: 2 periods", hourly(t),
			models.HeartbeatState{},
			at(t, 5, 5, 16), at(t, 5, 5, 16),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			state, _ := tt.sched.Signal(tt.state, at(t, 5, 3, 16), running)

			before, err := tt.sched.Evaluate(state, nil, tt.wantDeadline.Add(-time.Second))
			require.NoError(t, err)
			require.Nil(t, before.Overdue)
			sameTime(t, tt.wantDeadline, &before.DueAt)

			after, err := tt.sched.Evaluate(state, nil, tt.wantDeadline)
			require.NoError(t, err)
			require.NotNil(t, after.Overdue)
			require.Equal(t, timeout, after.Overdue.Status)
			require.Nil(t, after.Overdue.ExpectedAt)
			sameTime(t, at(t, 5, 3, 16), after.Overdue.RunStartedAt)
			sameTime(t, tt.wantDeadline, &after.Overdue.DeadlineAt)
			sameTime(t, tt.wantNext, after.Overdue.NextAt)
			require.Equal(t, int(timeout), *after.State.LastBeatStatus)
			require.Nil(t, heartbeatschedule.RunStartedAt(&after.State), "reported once")
		})
	}
}

func TestEvaluate_AfterAServerStopReportsTheLastOccurrenceOnly(t *testing.T) {
	t.Parallel()

	sched := weekdays(t, nil)
	state := models.HeartbeatState{ExpectedAt: ptr(at(t, 5, 3, 15))}

	// Friday 3:20: Friday's grace still runs, Thursday is the last one missed.
	evaluation, err := sched.Evaluate(state, nil, at(t, 8, 3, 20))
	require.NoError(t, err)
	sameTime(t, at(t, 7, 3, 15), evaluation.Overdue.ExpectedAt)
	sameTime(t, at(t, 11, 3, 15), evaluation.State.ExpectedAt)
	sameTime(t, at(t, 11, 3, 45), &evaluation.DueAt)

	again, err := sched.Evaluate(evaluation.State, nil, at(t, 8, 3, 21))
	require.NoError(t, err)
	require.Nil(t, again.Overdue)
}

func TestFirst_LeavesAnHourToANewCheck(t *testing.T) {
	t.Parallel()

	newCheck := func(created time.Time) *heartbeatschedule.Schedule {
		return schedule(t, &models.Check{CreatedAt: created, HeartbeatSettings: models.HeartbeatSettings{
			CronExpression: ptr("15 3 * * 1-5"), CronTimezone: ptr("Europe/Paris"),
		}})
	}

	soon := at(t, 5, 3, 0)
	sameTime(t, at(t, 6, 3, 15), newCheck(soon).First(&models.HeartbeatState{}, soon))

	exactly := at(t, 5, 2, 15)
	sameTime(t, at(t, 5, 3, 15), newCheck(exactly).First(&models.HeartbeatState{}, exactly))

	// It already receives its signals: nothing is left to set up.
	sameTime(t, at(t, 5, 3, 15),
		newCheck(soon).First(&models.HeartbeatState{LastBeatAt: &soon}, soon))

	require.Nil(t, hourly(t).First(&models.HeartbeatState{}, soon))
}

func TestEvaluate_PeriodWithGrace(t *testing.T) {
	t.Parallel()

	sched := hourly(t)
	state := models.HeartbeatState{LastBeatAt: ptr(at(t, 5, 10, 0)), LastBeatStatus: ptr(int(up))}
	lastResult := at(t, 5, 10, 0)

	onTime, err := sched.Evaluate(state, &lastResult, at(t, 5, 11, 9))
	require.NoError(t, err)
	require.Nil(t, onTime.Overdue)
	sameTime(t, at(t, 5, 11, 10), &onTime.DueAt)

	late, err := sched.Evaluate(state, &lastResult, at(t, 5, 11, 10))
	require.NoError(t, err)
	require.NotNil(t, late.Overdue)
	sameTime(t, at(t, 5, 11, 0), late.Overdue.ExpectedAt)
	sameTime(t, at(t, 5, 12, 0), late.Overdue.NextAt)
	sameTime(t, at(t, 5, 12, 10), &late.DueAt)

	lastResult = at(t, 5, 11, 10)
	again, err := sched.Evaluate(state, &lastResult, at(t, 5, 11, 11))
	require.NoError(t, err)
	require.Nil(t, again.Overdue, "the row of this deadline is already there")

	// Nothing received yet: 2 periods from the creation, then the grace.
	waiting, err := sched.Evaluate(models.HeartbeatState{}, nil, at(t, 4, 2, 9))
	require.NoError(t, err)
	require.Nil(t, waiting.Overdue)
	sameTime(t, at(t, 4, 2, 10), &waiting.DueAt)

	never, err := sched.Evaluate(models.HeartbeatState{}, nil, at(t, 4, 2, 10))
	require.NoError(t, err)
	require.NotNil(t, never.Overdue)
}

func TestExpectedAndDeadline(t *testing.T) {
	t.Parallel()

	sched := weekdays(t, ptr(3600))
	now := at(t, 5, 12, 0)

	sameTime(t, at(t, 6, 3, 15), sched.Expected(&models.HeartbeatState{}, now))

	deadline := sched.Deadline(&models.HeartbeatState{}, now)
	sameTime(t, at(t, 6, 3, 45), &deadline)

	deadline = sched.Deadline(&models.HeartbeatState{
		ExpectedAt: ptr(at(t, 6, 3, 15)), LastBeatAt: &now, LastBeatStatus: ptr(int(running)),
	}, now)
	sameTime(t, at(t, 5, 13, 0), &deadline)

	require.True(t, sched.RunDeadline(&models.HeartbeatState{LastBeatAt: &now}).IsZero())
}

func TestEvaluate_ComputesTheAwaitedOccurrence(t *testing.T) {
	t.Parallel()

	evaluation, err := weekdays(t, nil).Evaluate(models.HeartbeatState{}, nil, at(t, 5, 12, 0))
	require.NoError(t, err)
	require.Nil(t, evaluation.Overdue)
	sameTime(t, at(t, 6, 3, 15), evaluation.State.ExpectedAt)
}
