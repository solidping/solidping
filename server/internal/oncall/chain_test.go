package oncall

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errRead = errors.New("read failed")

const (
	paris   = "Europe/Paris"
	newYork = "America/New_York"
	sydney  = "Australia/Sydney"
)

func allDays() []int     { return []int{0, 1, 2, 3, 4, 5, 6} }
func workingDays() []int { return []int{0, 1, 2, 3, 4} }

func hoursOf(days []int, from, to string) models.ActiveHours {
	return models.ActiveHours{{Days: days, From: from, To: to}}
}

// newLink builds a daily schedule that started on 4 January 2027, with one user
// per name.
func newLink(zone string, hours models.ActiveHours, names ...string) *Schedule {
	model := models.NewOnCallSchedule("org", zone, zone, models.RotationTypeDaily)
	model.HandoffTime = "09:00"
	model.StartAt = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -7)
	model.ActiveHours = hours

	link := &Schedule{Model: model, Users: map[string]*models.User{}}

	for position, name := range names {
		user := models.NewUser(name + "@acme.test")
		user.Name = name
		link.Users[user.UID] = user
		link.Roster = append(link.Roster, models.NewOnCallScheduleUser(model.UID, user.UID, position))
	}

	return link
}

func at(t *testing.T, zone, value string) time.Time {
	t.Helper()

	loc, err := time.LoadLocation(zone)
	require.NoError(t, err)

	instant, err := time.ParseInLocation("2006-01-02 15:04", value, loc)
	require.NoError(t, err)

	return instant
}

// requireName checks who is on call, "" for nobody because of the hours.
func requireName(t *testing.T, chain *Chain, instant time.Time, name string) {
	t.Helper()

	answer, _, err := chain.At(t.Context(), instant)
	if name == "" {
		require.True(t, isOutsideHours(err), "%s: %v", instant, err)

		return
	}

	require.NoError(t, err, instant)
	require.Equal(t, name, answer.User.Name, instant)
}

// requireNoGap checks every minute boundary that matters: the slots of the window
// follow each other and all have somebody.
func requireNoGap(t *testing.T, chain *Chain, from, until time.Time) {
	t.Helper()

	slots, err := chain.Slots(t.Context(), from, until)
	require.NoError(t, err)
	require.True(t, slots[0].From.Equal(from))
	require.True(t, slots[len(slots)-1].To.Equal(until))

	for i := range slots {
		require.NotNil(t, slots[i].User, "nobody from %s to %s", slots[i].From, slots[i].To)

		if i > 0 {
			require.True(t, slots[i-1].To.Equal(slots[i].From))
		}
	}
}

func TestChainOfficeThenNights(t *testing.T) {
	t.Parallel()

	chain := &Chain{Links: []*Schedule{
		newLink(paris, hoursOf(workingDays(), "09:00", "18:00"), "office"),
		newLink(paris, nil, "nights"),
	}}

	requireName(t, chain, at(t, paris, "2027-01-04 00:00"), "nights") // Monday before the opening
	requireName(t, chain, at(t, paris, "2027-01-04 08:59"), "nights")
	requireName(t, chain, at(t, paris, "2027-01-04 09:00"), "office")
	requireName(t, chain, at(t, paris, "2027-01-04 17:59"), "office")
	requireName(t, chain, at(t, paris, "2027-01-04 18:00"), "nights")
	requireName(t, chain, at(t, paris, "2027-01-09 12:00"), "nights") // Saturday

	requireNoGap(t, chain, at(t, paris, "2027-01-01 00:00"), at(t, paris, "2028-01-01 00:00"))
}

func TestChainWithoutNextWaitsForTheOpening(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	chain := &Chain{Links: []*Schedule{newLink(paris, hoursOf(workingDays(), "09:00", "18:00"), "office")}}

	_, until, err := chain.At(t.Context(), at(t, paris, "2027-01-09 02:14")) // Saturday

	var outside *OutsideHoursError

	r.ErrorAs(err, &outside)
	r.True(outside.NextActiveAt.Equal(at(t, paris, "2027-01-11 09:00")))
	r.True(until.Equal(outside.NextActiveAt))
	r.Contains(err.Error(), "2027-01-11T08:00:00Z")

	// The calendar has one slot without anybody for the whole week-end.
	slots, err := chain.Slots(t.Context(), at(t, paris, "2027-01-08 12:00"), at(t, paris, "2027-01-11 12:00"))
	r.NoError(err)
	r.Len(slots, 3)
	r.Nil(slots[1].User)
	r.Nil(slots[1].Schedule)
	r.True(slots[1].From.Equal(at(t, paris, "2027-01-08 18:00")))
	r.True(slots[1].To.Equal(at(t, paris, "2027-01-11 09:00")))
}

// Three teams whose hours fit in winter leave 1 to 2 empty hours a day from
// 14 March to 7 November when they stand side by side. With the last one always
// on, every instant has somebody.
func TestChainFollowsTheSun(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	links := []*Schedule{
		newLink(paris, hoursOf(allDays(), "08:00", "16:00"), "paris"),
		newLink(newYork, hoursOf(allDays(), "10:00", "17:00"), "new-york"),
		newLink(sydney, hoursOf(allDays(), "09:00", "18:00"), "sydney"),
	}
	from, until := at(t, paris, "2027-01-01 00:00"), at(t, paris, "2028-01-01 00:00")

	// Control: side by side, the clock changes open a hole.
	sideBySide := []*models.OnCallSchedule{links[0].Model, links[1].Model, links[2].Model}
	gap, found, err := FirstGap(sideBySide, from, until)
	r.NoError(err)
	r.True(found)
	r.True(gap.After(at(t, paris, "2027-03-13 00:00")), gap)
	r.True(gap.Before(at(t, paris, "2027-04-05 00:00")), gap)

	links[2].Model.ActiveHours = nil
	_, found, err = FirstGap(sideBySide, from, until)
	r.NoError(err)
	r.False(found)

	chain := &Chain{Links: links}
	requireNoGap(t, chain, from, until)

	for _, day := range []string{"2027-03-14", "2027-03-28", "2027-04-04", "2027-10-03", "2027-10-31", "2027-11-07"} {
		requireName(t, chain, at(t, paris, day+" 07:59"), "sydney")
		requireName(t, chain, at(t, paris, day+" 08:00"), "paris")
		requireName(t, chain, at(t, paris, day+" 15:59"), "paris")
		requireName(t, chain, at(t, newYork, day+" 16:59"), "new-york")
		requireName(t, chain, at(t, newYork, day+" 17:00"), "sydney")
	}
}

func TestHoursCrossMidnightOnClockChanges(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	link := newLink(paris, hoursOf(allDays(), "22:00", "06:00"), "nights")

	for day, want := range map[string]time.Duration{
		"2027-03-27": 7 * time.Hour,
		"2027-10-30": 9 * time.Hour,
		"2027-06-01": 8 * time.Hour,
	} {
		opening := at(t, paris, day+" 22:00")
		active, closing, err := link.activeAt(opening)
		r.NoError(err)
		r.True(active, day)
		r.Equal(want, closing.Sub(opening), day)
	}

	// The range belongs to the day it starts: Friday night ends on Saturday.
	friday := &Chain{Links: []*Schedule{newLink(paris, hoursOf([]int{4}, "22:00", "06:00"), "friday")}}
	requireName(t, friday, at(t, paris, "2027-01-08 21:59"), "")
	requireName(t, friday, at(t, paris, "2027-01-09 05:59"), "friday")
	requireName(t, friday, at(t, paris, "2027-01-09 06:00"), "")
	requireName(t, friday, at(t, paris, "2027-01-08 05:00"), "")
}

func TestHoursSkippedByAClockChange(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	change := time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC)

	// 02:30 does not exist on 28 March: the range opens when the clock jumps.
	link := newLink(paris, hoursOf([]int{6}, "02:30", "05:00"), "sunday")
	active, next, err := link.activeAt(change.Add(-time.Hour))
	r.NoError(err)
	r.False(active)
	r.True(next.Equal(change), next)

	// A range that falls entirely in the hour that is skipped comes back a week later.
	gone := newLink(paris, hoursOf([]int{6}, "02:10", "02:40"), "sunday")
	active, next, err = gone.activeAt(at(t, paris, "2027-03-27 12:00"))
	r.NoError(err)
	r.False(active)
	r.True(next.Equal(at(t, paris, "2027-04-04 02:10")), next)

	day := time.Date(2027, 3, 28, 0, 0, 0, 0, time.UTC)
	losAngeles, err := time.LoadLocation("America/Los_Angeles")
	r.NoError(err)
	r.True(wallClock(day.AddDate(0, 0, -14), 2, 30, losAngeles).Equal(
		time.Date(2027, 3, 14, 10, 0, 0, 0, time.UTC)), "a zone west of UTC too")
}

func TestHoursThatTouchOverlapOrLastADay(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	link := newLink(paris, models.ActiveHours{
		{Days: []int{0}, From: "09:00", To: "12:00"},
		{Days: []int{0}, From: "12:00", To: "14:00"},
		{Days: []int{0}, From: "13:00", To: "18:00"},
		{Days: []int{0}, From: "10:00", To: "11:00"},
	}, "alice")

	_, closing, err := link.activeAt(at(t, paris, "2027-01-04 09:00"))
	r.NoError(err)
	r.True(closing.Equal(at(t, paris, "2027-01-04 18:00")), closing)

	wholeDay := newLink(paris, hoursOf([]int{2}, "08:00", "08:00"), "alice")
	_, closing, err = wholeDay.activeAt(at(t, paris, "2027-01-06 08:00"))
	r.NoError(err)
	r.True(closing.Equal(at(t, paris, "2027-01-07 08:00")), closing)

	// Every day for 24 hours never closes.
	always := newLink(paris, hoursOf(allDays(), "08:00", "08:00"), "alice")
	active, closing, err := always.activeAt(at(t, paris, "2027-01-06 08:00"))
	r.NoError(err)
	r.True(active)
	r.True(closing.IsZero())
	requireNoGap(t, &Chain{Links: []*Schedule{always}}, at(t, paris, "2027-01-06 08:00"), at(t, paris, "2027-02-06 08:00"))

	_, found, err := FirstGap([]*models.OnCallSchedule{always.Model}, at(t, paris, "2027-01-06 08:00"),
		at(t, paris, "2028-01-06 08:00"))
	r.NoError(err)
	r.False(found)
}

// The days without any active time do not move a daily rotation on. If they did,
// 2 of 7 people on weekdays would never be on call.
func TestDailyRotationSkipsTheDaysOff(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	names := []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	link := newLink(paris, hoursOf(workingDays(), "09:00", "18:00"), names...)
	link.Model.StartAt = at(t, paris, "2027-01-04 09:00")
	chain := &Chain{Links: []*Schedule{link}}
	turns := map[string]int{}

	for day := range 50 * 7 {
		answer, _, err := chain.At(t.Context(), link.Model.StartAt.AddDate(0, 0, day).Add(time.Hour))
		if isOutsideHours(err) {
			continue
		}

		r.NoError(err)

		turns[answer.User.Name]++
	}

	r.Len(turns, len(names))

	for name, days := range turns {
		r.GreaterOrEqual(days, 35, name)
		r.LessOrEqual(days, 36, name)
	}

	// Friday then Monday are two turns in a row.
	requireName(t, chain, at(t, paris, "2027-01-08 10:00"), "fri")
	requireName(t, chain, at(t, paris, "2027-01-11 10:00"), "sat")

	// A weekly rotation does not change with the hours.
	weekday := 0
	weekly := newLink(paris, hoursOf([]int{5}, "09:00", "18:00"), "one", "two")
	weekly.Model.RotationType = models.RotationTypeWeekly
	weekly.Model.HandoffWeekday = &weekday
	weekly.Model.StartAt = at(t, paris, "2027-01-04 09:00")
	requireName(t, &Chain{Links: []*Schedule{weekly}}, at(t, paris, "2027-01-09 10:00"), "one")
	requireName(t, &Chain{Links: []*Schedule{weekly}}, at(t, paris, "2027-01-16 10:00"), "two")
}

func TestOverrideNeverChangesTheHours(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	office := newLink(paris, hoursOf(workingDays(), "09:00", "18:00"), "office")
	replacement := models.NewUser("replacement@acme.test")
	replacement.Name = "replacement"
	office.Users[replacement.UID] = replacement
	office.Overrides = []*models.OnCallScheduleOverride{models.NewOnCallScheduleOverride(
		office.Model.UID, replacement.UID, at(t, paris, "2027-01-04 00:00"), at(t, paris, "2027-01-11 00:00"))}

	chain := &Chain{Links: []*Schedule{office, newLink(paris, nil, "nights")}}
	requireName(t, chain, at(t, paris, "2027-01-05 10:00"), "replacement")
	requireName(t, chain, at(t, paris, "2027-01-05 22:00"), "nights")

	answer, _, err := chain.At(t.Context(), at(t, paris, "2027-01-05 10:00"))
	r.NoError(err)
	r.Equal(office.Overrides[0], answer.Override)
}

// A schedule of the chain that is empty, deleted or not started fails as it does
// alone: no wait, and the schedule after it is not asked.
func TestChainStopsAtAScheduleThatFails(t *testing.T) {
	t.Parallel()

	night := at(t, paris, "2027-01-05 22:00")
	officeHours := hoursOf(workingDays(), "09:00", "18:00")
	later := newLink(paris, nil, "later")
	later.Model.StartAt = at(t, paris, "2027-02-01 00:00")

	for name, tc := range map[string]struct {
		chain *Chain
		err   error
	}{
		"empty": {&Chain{Links: []*Schedule{
			newLink(paris, officeHours, "office"),
			newLink(paris, hoursOf(allDays(), "18:00", "09:00")),
			newLink(paris, nil, "third"),
		}}, ErrNoUsers},
		"not started": {&Chain{Links: []*Schedule{newLink(paris, officeHours, "office"), later}}, ErrNotYetActive},
		"deleted": {
			&Chain{Links: []*Schedule{newLink(paris, officeHours, "office")}, Missing: true}, ErrScheduleNotFound,
		},
		"empty at opening": {&Chain{Links: []*Schedule{newLink(paris, officeHours)}}, ErrNoUsers},
	} {
		_, _, err := tc.chain.At(t.Context(), night)
		require.ErrorIs(t, err, tc.err, name)
	}

	// In the calendar, the hours that fail have nobody, and the rest is shown.
	slots, err := (&Chain{Links: []*Schedule{newLink(paris, officeHours, "office"), later}}).Slots(
		t.Context(), night, at(t, paris, "2027-01-06 12:00"))
	require.NoError(t, err)
	require.Len(t, slots, 2)
	require.Nil(t, slots[0].User)
	require.Equal(t, "office", slots[1].User.Name)

	_, err = (&Chain{Links: []*Schedule{newLink(paris, officeHours)}}).Slots(t.Context(), night, night.Add(24*time.Hour))
	require.ErrorIs(t, err, ErrNoUsers)
}

func TestFollowStopsAtALoop(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	first := newLink(paris, hoursOf([]int{0}, "09:00", "18:00"), "first").Model
	second := newLink(paris, hoursOf([]int{1}, "09:00", "18:00"), "second").Model
	first.OffHoursScheduleUID, second.OffHoursScheduleUID = &second.UID, &first.UID

	byUID := map[string]*models.OnCallSchedule{first.UID: first, second.UID: second}
	lookup := func(uid string) (*models.OnCallSchedule, error) { return byUID[uid], nil }

	chain, missing, err := Follow(first, lookup)
	r.NoError(err)
	r.False(missing)
	r.Equal([]*models.OnCallSchedule{first, second}, chain)

	delete(byUID, second.UID)

	chain, missing, err = Follow(first, lookup)
	r.NoError(err)
	r.True(missing)
	r.Len(chain, 1)

	_, _, err = Follow(first, func(string) (*models.OnCallSchedule, error) { return nil, errRead })
	r.ErrorIs(err, errRead)
}

func TestValidateHours(t *testing.T) {
	t.Parallel()

	require.NoError(t, ValidateHours(hoursOf(workingDays(), "09:00", "18:00")))

	for name, hours := range map[string]models.ActiveHours{
		"none":         {},
		"too many":     make(models.ActiveHours, MaxRanges+1),
		"no day":       hoursOf(nil, "09:00", "18:00"),
		"bad day":      hoursOf([]int{7}, "09:00", "18:00"),
		"negative day": hoursOf([]int{-1}, "09:00", "18:00"),
		"bad from":     hoursOf([]int{1}, "9:00", "18:00"),
		"bad to":       hoursOf([]int{1}, "09:00", "24:00"),
	} {
		require.ErrorIs(t, ValidateHours(hours), ErrInvalidHours, name)
	}
}

// Rows written by hand: the answer is an error, never a panic or a wrong person.
func TestBrokenRowsAreErrors(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	now := at(t, paris, "2027-01-04 10:00")

	for name, tc := range map[string]struct {
		change func(*models.OnCallSchedule)
		err    error
	}{
		"from":     {func(m *models.OnCallSchedule) { m.ActiveHours = hoursOf(allDays(), "x", "18:00") }, ErrInvalidHours},
		"to":       {func(m *models.OnCallSchedule) { m.ActiveHours = hoursOf(allDays(), "09:00", "x") }, ErrInvalidHours},
		"zone":     {func(m *models.OnCallSchedule) { m.Timezone = "Nowhere" }, ErrInvalidTimezone},
		"handoff":  {func(m *models.OnCallSchedule) { m.HandoffTime = "x" }, ErrInvalidClock},
		"rotation": {func(m *models.OnCallSchedule) { m.RotationType = "x" }, ErrRotationOutOfBounds},
	} {
		link := newLink(paris, hoursOf(allDays(), "09:00", "18:00"), "alice")
		tc.change(link.Model)

		_, _, err := (&Chain{Links: []*Schedule{link}}).At(t.Context(), now)
		r.ErrorIs(err, tc.err, name)
	}

	broken := newLink(paris, hoursOf(allDays(), "x", "18:00"), "alice")
	_, _, err := FirstGap([]*models.OnCallSchedule{broken.Model}, now, now.Add(time.Hour))
	r.ErrorIs(err, ErrInvalidHours)

	_, err = broken.counts(period{start: now, end: now.Add(time.Hour)}, 9, 0)
	r.ErrorIs(err, ErrInvalidHours)

	noZone := newLink(paris, nil, "alice")
	noZone.Model.Timezone = "Nowhere"
	_, _, err = (&Chain{Links: []*Schedule{noZone}}).At(t.Context(), now)
	r.ErrorIs(err, ErrInvalidTimezone)
}
