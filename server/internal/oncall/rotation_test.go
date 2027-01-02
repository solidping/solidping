package oncall

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// nextHandoff and periodIndex are the rotation math. The spec calls
// these out as the place where bugs hide ("Don't skimp"), so the tests
// exercise the full DST + weekday-arithmetic surface in real IANA zones
// before any DB-backed flow runs.

func TestNextHandoffDailyWalksOneDay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Europe/Paris")
	r.NoError(err)

	// Tuesday 2026-05-05 08:00 local. Daily 09:00 handoff → next is the
	// same day 09:00.
	current := time.Date(2026, 5, 5, 8, 0, 0, 0, loc)
	next := nextHandoff(current, models.RotationTypeDaily, nil, 9, 0, loc)
	r.Equal(time.Date(2026, 5, 5, 9, 0, 0, 0, loc), next)

	// 09:01 same day → next handoff is tomorrow 09:00. Strictly-after
	// semantics matter: a `current == handoff` should advance, not stick.
	current = time.Date(2026, 5, 5, 9, 1, 0, 0, loc)
	next = nextHandoff(current, models.RotationTypeDaily, nil, 9, 0, loc)
	r.Equal(time.Date(2026, 5, 6, 9, 0, 0, 0, loc), next)
}

func TestNextHandoffWeeklyFindsTargetDay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Europe/Paris")
	r.NoError(err)

	// Sunday 2026-05-03 23:59 local, weekly Monday-09:00 handoff →
	// next is Monday 2026-05-04 09:00.
	mon := 0
	current := time.Date(2026, 5, 3, 23, 59, 0, 0, loc)
	next := nextHandoff(current, models.RotationTypeWeekly, &mon, 9, 0, loc)
	r.Equal(time.Date(2026, 5, 4, 9, 0, 0, 0, loc), next)
	r.Equal(time.Monday, next.Weekday())

	// Monday 09:01 → next is the Monday after, 09:00.
	current = time.Date(2026, 5, 4, 9, 1, 0, 0, loc)
	next = nextHandoff(current, models.RotationTypeWeekly, &mon, 9, 0, loc)
	r.Equal(time.Date(2026, 5, 11, 9, 0, 0, 0, loc), next)
}

func TestNextHandoffDSTSpringForwardEuropeParis(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Europe/Paris")
	r.NoError(err)

	// Europe/Paris springs forward on the last Sunday of March; in 2026
	// that's Sunday 2026-03-29 02:00 → 03:00 local. A Sunday 09:00 weekly
	// handoff must stay at 09:00 local both before and after — never
	// drifting to 08:00 or 10:00.
	sun := 6                                       // Mon=0..Sun=6
	pre := time.Date(2026, 3, 22, 9, 1, 0, 0, loc) // Sunday before DST
	post := nextHandoff(pre, models.RotationTypeWeekly, &sun, 9, 0, loc)
	r.Equal(time.Date(2026, 3, 29, 9, 0, 0, 0, loc), post, "post-DST handoff stays at 09:00 local")
	r.Equal(time.Sunday, post.Weekday())
	// And the wall-clock hour must read 09 in the local zone.
	r.Equal(9, post.In(loc).Hour())
}

func TestNextHandoffDSTSouthernHemisphereAuckland(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Pacific/Auckland")
	r.NoError(err)

	// Pacific/Auckland transitions opposite Europe/Paris. April 2026
	// fall-back is Sunday 5 April 03:00 → 02:00. A weekly Sunday 09:00
	// handoff must still land at 09:00 local.
	sun := 6
	pre := time.Date(2026, 3, 29, 9, 1, 0, 0, loc)
	post := nextHandoff(pre, models.RotationTypeWeekly, &sun, 9, 0, loc)
	r.Equal(time.Date(2026, 4, 5, 9, 0, 0, 0, loc), post)
	r.Equal(9, post.In(loc).Hour())
}

// Samoa had no 30 December 2011. Looking for the next handoff used to loop forever
// on the 29th.
func TestNextHandoffOverASkippedDay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Pacific/Apia")
	r.NoError(err)

	current := time.Date(2011, 12, 29, 9, 0, 0, 0, loc)
	next := nextHandoff(current, models.RotationTypeDaily, nil, 9, 0, loc)
	r.Equal(time.Date(2011, 12, 31, 9, 0, 0, 0, loc), next)

	friday := 4
	next = nextHandoff(current, models.RotationTypeWeekly, &friday, 9, 0, loc)
	r.Equal(time.Date(2012, 1, 6, 9, 0, 0, 0, loc), next)
}

func TestComputePeriodIndexWeeklyParis(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Europe/Paris")
	r.NoError(err)

	mon := 0
	startAt := time.Date(2026, 5, 4, 9, 0, 0, 0, loc) // Monday 09:00 local
	schedule := &models.OnCallSchedule{
		Timezone:       "Europe/Paris",
		RotationType:   models.RotationTypeWeekly,
		HandoffTime:    "09:00",
		HandoffWeekday: &mon,
		StartAt:        startAt,
	}

	// At StartAt itself, no handoff has happened yet (periodIndex
	// counts handoffs <= instant). Period index = 0 → user position 0.
	idx, err := periodIndex(t, schedule, startAt)
	r.NoError(err)
	r.Equal(int64(0), idx)

	// Tuesday — still inside the first slot — period index stays 0.
	idx, err = periodIndex(t, schedule, startAt.Add(24*time.Hour))
	r.NoError(err)
	r.Equal(int64(0), idx)

	// Next Monday 09:00 — first handoff has happened → period index 1.
	idx, err = periodIndex(t, schedule, startAt.Add(7*24*time.Hour))
	r.NoError(err)
	r.Equal(int64(1), idx)

	// 26 weeks out (calendar-aware so DST doesn't shift the local hour) →
	// period index 26.
	idx, err = periodIndex(t, schedule, startAt.AddDate(0, 0, 26*7))
	r.NoError(err)
	r.Equal(int64(26), idx)
}

func TestComputePeriodIndexDaily(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	loc, err := time.LoadLocation("Europe/Paris")
	r.NoError(err)

	startAt := time.Date(2026, 5, 4, 9, 0, 0, 0, loc)
	schedule := &models.OnCallSchedule{
		Timezone:     "Europe/Paris",
		RotationType: models.RotationTypeDaily,
		HandoffTime:  "09:00",
		StartAt:      startAt,
	}

	idx, err := periodIndex(t, schedule, startAt)
	r.NoError(err)
	r.Equal(int64(0), idx)

	// One day later, exactly at handoff → 1.
	idx, err = periodIndex(t, schedule, startAt.Add(24*time.Hour))
	r.NoError(err)
	r.Equal(int64(1), idx)

	// 30 days later → 30.
	idx, err = periodIndex(t, schedule, startAt.Add(30*24*time.Hour))
	r.NoError(err)
	r.Equal(int64(30), idx)
}

func TestMondayBased(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	r.Equal(time.Monday, mondayBased(0))
	r.Equal(time.Tuesday, mondayBased(1))
	r.Equal(time.Saturday, mondayBased(5))
	r.Equal(time.Sunday, mondayBased(6))
	r.Equal(time.Monday, mondayBased(7)) // wraps
}

func TestParseClock(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	hour, minute, err := ParseClock("09:00")
	r.NoError(err)
	r.Equal(9, hour)
	r.Equal(0, minute)

	hour, minute, err = ParseClock("23:59")
	r.NoError(err)
	r.Equal(23, hour)
	r.Equal(59, minute)

	for _, bad := range []string{"", "9", "9:00:00", "24:00", "12:60", "ab:cd", "-1:00"} {
		_, _, parseErr := ParseClock(bad)
		r.ErrorIs(parseErr, ErrInvalidClock, "input=%q", bad)
	}
}

func TestCovers(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	start := time.Date(2026, 5, 5, 9, 0, 0, 0, time.UTC)
	end := time.Date(2026, 5, 6, 9, 0, 0, 0, time.UTC)
	override := &models.OnCallScheduleOverride{StartAt: start, EndAt: end}

	r.True(covers(override, start), "start is inclusive")
	r.True(covers(override, start.Add(time.Hour)))
	r.False(covers(override, end), "end is exclusive")
	r.False(covers(override, start.Add(-time.Second)))
}

// periodIndex is the number of handoffs between the start of a schedule and instant.
func periodIndex(t *testing.T, model *models.OnCallSchedule, instant time.Time) (int64, error) {
	t.Helper()

	found, err := (&Schedule{Model: model}).periodAt(t.Context(), instant)

	return found.index, err
}

// fullHours are as many ranges as a schedule takes, which cover every day but leave
// no active time on weekends when weekend is false.
func fullHours(weekend bool) models.ActiveHours {
	days := workingDays()
	if weekend {
		days = allDays()
	}

	hours := make(models.ActiveHours, 0, MaxRanges)
	for i := range MaxRanges {
		hours = append(hours, models.ActiveHoursRange{
			Days: days, From: fmt.Sprintf("%02d:10", i), To: fmt.Sprintf("%02d:40", i),
		})
	}

	return hours
}

// A walk of 540 years works the hours out around the clock changes only: in New
// York, a dozen turns a year at most instead of 365.
func TestOldDailyScheduleWorksOutItsHoursRarely(t *testing.T) {
	t.Parallel()

	const years = 540

	now := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)

	for zone, limit := range map[string]int{"UTC": 10, newYork: 14 * years} {
		for _, weekend := range []bool{false, true} {
			link := newLink(zone, fullHours(weekend), "alice")
			link.Model.StartAt = now.AddDate(-years, 0, 0)

			_, err := link.periodAt(t.Context(), now)
			require.NoError(t, err)
			require.Positive(t, link.worked)
			require.LessOrEqual(t, link.worked, limit, zone)
		}
	}
}

func TestWalkStopsWithItsContext(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	now := at(t, paris, "2027-01-05 10:00")
	link := newLink(paris, hoursOf(workingDays(), "09:00", "18:00"), "alice")
	chain := &Chain{Links: []*Schedule{link}}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := link.periodAt(ctx, now)
	r.ErrorIs(err, context.Canceled)
	r.Zero(link.worked)

	_, _, err = chain.At(ctx, now)
	r.ErrorIs(err, context.Canceled)

	_, err = chain.Slots(ctx, now, now.AddDate(0, 0, 7))
	r.ErrorIs(err, context.Canceled)

	// Not even an override answers: until when is not known.
	override := models.NewOnCallScheduleOverride(
		link.Model.UID, link.Roster[0].UserUID, now.Add(-time.Hour), now.Add(time.Hour))
	link.Overrides = []*models.OnCallScheduleOverride{override}
	_, _, err = chain.At(ctx, now)
	r.ErrorIs(err, context.Canceled)

	// The same schedule answers once it is asked with a live context.
	answer, _, err := chain.At(t.Context(), now)
	r.NoError(err)
	r.Equal(override, answer.Override)
}

// stopAfter is a context that ends once it has been looked at a number of times.
type stopAfter struct {
	context.Context //nolint:containedctx // a context that wraps another

	looks int
}

func (c *stopAfter) Err() error {
	c.looks--
	if c.looks < 0 {
		return context.DeadlineExceeded
	}

	return nil
}

func TestWalkStopsOnTheWay(t *testing.T) {
	t.Parallel()

	link := newLink(paris, nil, "alice")
	link.Model.StartAt = link.Model.StartAt.AddDate(-20, 0, 0)

	_, err := link.periodAt(&stopAfter{Context: t.Context(), looks: 5}, at(t, paris, "2027-01-05 10:00"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// An instant that the walk cannot reach is only walked to once.
func TestOutOfReachIsRemembered(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	link := newLink(paris, hoursOf(workingDays(), "09:00", "18:00"), "alice")
	far := link.Model.StartAt.AddDate(600, 0, 0)

	_, err := link.periodAt(t.Context(), far)
	r.ErrorIs(err, ErrRotationOutOfBounds)

	worked := link.worked
	_, err = link.periodAt(t.Context(), far.AddDate(0, 0, 1))
	r.ErrorIs(err, ErrRotationOutOfBounds)
	r.Equal(worked, link.worked)

	_, err = link.periodAt(t.Context(), link.Model.StartAt.AddDate(0, 1, 0))
	r.NoError(err)
}

// walkEveryTurn is the plain computation: the hours are worked out for each turn.
// It calls visit with every turn that starts before until.
func walkEveryTurn(t *testing.T, link *Schedule, until time.Time, visit func(turn period)) {
	t.Helper()

	r := require.New(t)
	hour, minute, err := ParseClock(link.Model.HandoffTime)
	r.NoError(err)
	loc, err := link.location()
	r.NoError(err)

	start := link.Model.StartAt.In(loc)
	turn := period{start: start, end: link.handoffAfter(start, hour, minute, loc)}

	for turn.start.Before(until) {
		visit(turn)

		works, err := link.worksBetween(turn.start, turn.end)
		r.NoError(err)

		if works {
			turn.index++
		}

		turn.start, turn.end = turn.end, link.handoffAfter(turn.end, hour, minute, loc)
	}
}

// Keeping the answer of each weekday changes no turn, in zones whose clocks change
// at midnight (Sao Paulo, Beirut, Havana), by half an hour (Lord Howe), twice more
// around Ramadan (Casablanca), or that skipped a day (Apia, 30 December 2011).
func TestTurnsAreThoseOfThePlainWalk(t *testing.T) {
	t.Parallel()

	zones := []string{
		paris, newYork, "America/Sao_Paulo", "Asia/Beirut", "America/Havana",
		"Australia/Lord_Howe", "Africa/Casablanca", "Pacific/Apia", "UTC",
	}
	samples := map[string]models.ActiveHours{
		"weekdays":      hoursOf(workingDays(), "09:00", "18:00"),
		"past midnight": hoursOf([]int{1, 4}, "22:00", "06:00"),
		"weekend":       {{Days: []int{5}, From: "08:00", To: "08:00"}, {Days: []int{6}, From: "10:00", To: "12:00"}},
		"skipped hour":  hoursOf([]int{6}, "02:10", "02:40"),
		"at midnight":   {{Days: []int{6}, From: "00:00", To: "00:30"}, {Days: []int{2, 4}, From: "23:30", To: "00:00"}},
	}

	for _, zone := range zones {
		t.Run(zone, func(t *testing.T) {
			t.Parallel()

			for name, hours := range samples {
				for _, handoff := range []string{"00:00", "02:30", "09:00"} {
					link := newLink(zone, hours, "alice")
					link.Model.HandoffTime = handoff
					link.Model.StartAt = time.Date(2009, 1, 7, 15, 20, 30, 0, time.UTC)
					plain := *link

					walkEveryTurn(t, &plain, link.Model.StartAt.AddDate(6, 0, 0), func(want period) {
						got, err := link.periodAt(t.Context(), want.start)
						require.NoError(t, err)

						if got != want {
							require.Equal(t, want, got, "%s, handoff at %s", name, handoff)
						}
					})

					require.Less(t, link.worked, plain.worked/5, "%s, handoff at %s", name, handoff)
				}
			}
		})
	}
}

func TestOnlyOrdinaryTurnsAreKept(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	nextDay := func(start time.Time) period { return period{start: start, end: start.AddDate(0, 0, 1)} }

	r.True(ordinary(nextDay(at(t, paris, "2026-06-01 09:00")), 9, 0))
	r.False(ordinary(nextDay(at(t, paris, "2026-06-01 09:20")), 9, 0), "the first turn")
	r.False(ordinary(nextDay(at(t, paris, "2026-03-28 09:00")), 9, 0), "a day of 23 hours")
	r.False(ordinary(nextDay(at(t, paris, "2026-03-27 09:00")), 9, 0), "the day before")
	r.False(ordinary(nextDay(at(t, paris, "2026-03-29 09:00")), 9, 0), "the day after")
}

// Hours that cannot be read are an error for an ordinary turn too, and nothing is
// kept of it.
func TestBrokenHoursAreNotKept(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	link := newLink(paris, hoursOf(allDays(), "x", "18:00"), "alice")
	start := at(t, paris, "2026-06-01 09:00")

	_, err := link.counts(period{start: start, end: start.AddDate(0, 0, 1)}, 9, 0)
	r.ErrorIs(err, ErrInvalidHours)
	r.Equal([7]weekdayCount{}, link.weekdays)
}
