package oncall

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// MaxRanges bounds the ranges of one schedule.
const MaxRanges = 20

// Reasons the hours of a schedule are refused.
var (
	ErrInvalidHours = errors.New("invalid on-call hours")

	errRangeCount = fmt.Errorf("%w: give 1 to %d ranges, or null for always", ErrInvalidHours, MaxRanges)
	errRangeDays  = fmt.Errorf("%w: a range needs at least one day", ErrInvalidHours)
	errRangeTwice = fmt.Errorf("%w: a range names each day once", ErrInvalidHours)
	errRangeDay   = fmt.Errorf("%w: a day is between 0 (Mon) and 6 (Sun)", ErrInvalidHours)
	errRangeClock = fmt.Errorf("%w: a time is HH:MM, from 00:00 to 23:59", ErrInvalidHours)
)

var clockPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// ValidateHours checks hours that are about to be saved.
func ValidateHours(hours models.ActiveHours) error {
	if len(hours) == 0 || len(hours) > MaxRanges {
		return errRangeCount
	}

	for i := range hours {
		if len(hours[i].Days) == 0 {
			return errRangeDays
		}

		var named [7]bool

		for _, day := range hours[i].Days {
			if day < 0 || day > 6 {
				return errRangeDay
			}

			if named[day] {
				return errRangeTwice
			}

			named[day] = true
		}

		if !clockPattern.MatchString(hours[i].From) || !clockPattern.MatchString(hours[i].To) {
			return errRangeClock
		}
	}

	return nil
}

// searchDays are how far the next change of the hours is looked for, in days.
// The hours repeat every week, and a range that falls in the hour a clock change
// skips comes back the week after.
var searchDays = []int{2, 15} //nolint:gochecknoglobals // constant list

// interval is a stretch of time, end excluded.
type interval struct {
	from time.Time
	to   time.Time
}

// activeAt tells whether instant is inside the hours of the schedule, and when
// that changes next (zero: never).
func (s *Schedule) activeAt(instant time.Time) (bool, time.Time, error) {
	if s.Model.ActiveHours == nil {
		return true, time.Time{}, nil
	}

	active := false

	for _, days := range searchDays {
		until := instant.AddDate(0, 0, days)

		open, err := s.openings(instant, until)
		if err != nil {
			return false, time.Time{}, err
		}

		for i := range open {
			stretch := &open[i]

			if !stretch.to.After(instant) {
				continue
			}

			active = !stretch.from.After(instant)
			change := stretch.from

			if active {
				change = stretch.to
			}

			if change.Before(until) {
				return active, change, nil
			}

			break
		}
	}

	return active, time.Time{}, nil
}

// worksBetween tells whether the schedule has any active time in [from, until).
func (s *Schedule) worksBetween(from, until time.Time) (bool, error) {
	open, err := s.openings(from, until)
	if err != nil {
		return false, err
	}

	for i := range open {
		stretch := &open[i]

		if stretch.from.Before(until) && stretch.to.After(from) {
			return true, nil
		}
	}

	return false, nil
}

// openings returns the stretches covered by the hours, in order and without
// overlap, for every range that starts between the day before from and the day of
// until. A range lasts 24 hours at most, so nothing that touches [from, until) is
// missing.
func (s *Schedule) openings(from, until time.Time) ([]interval, error) {
	s.worked++

	loc, err := s.location()
	if err != nil {
		return nil, err
	}

	first, last := from.In(loc), until.In(loc)
	end := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, time.UTC)

	var found []interval

	// Days are counted in UTC, where each has 24 hours.
	day := time.Date(first.Year(), first.Month(), first.Day()-1, 0, 0, 0, 0, time.UTC)
	for ; !day.After(end); day = day.AddDate(0, 0, 1) {
		for i := range s.Model.ActiveHours {
			stretch, covered, err := rangeOn(&s.Model.ActiveHours[i], day, loc)
			if err != nil {
				return nil, err
			}

			if covered {
				found = append(found, stretch)
			}
		}
	}

	return merge(found), nil
}

// rangeOn places a range on the day it starts.
func rangeOn(hours *models.ActiveHoursRange, day time.Time, loc *time.Location) (interval, bool, error) {
	covered := false

	for _, weekday := range hours.Days {
		covered = covered || mondayBased(weekday) == day.Weekday()
	}

	if !covered {
		return interval{}, false, nil
	}

	fromHour, fromMinute, err := ParseClock(hours.From)
	if err != nil {
		return interval{}, false, fmt.Errorf("%w: %w", ErrInvalidHours, err)
	}

	toHour, toMinute, err := ParseClock(hours.To)
	if err != nil {
		return interval{}, false, fmt.Errorf("%w: %w", ErrInvalidHours, err)
	}

	last := day
	if toHour*60+toMinute <= fromHour*60+fromMinute {
		last = day.AddDate(0, 0, 1)
	}

	stretch := interval{
		from: wallClock(day, fromHour, fromMinute, loc),
		to:   wallClock(last, toHour, toMinute, loc),
	}

	return stretch, stretch.to.After(stretch.from), nil
}

// wallClock is the instant a clock of the zone shows hour:minute on a day. A time
// that a clock change skips is the instant of the change.
func wallClock(day time.Time, hour, minute int, loc *time.Location) time.Time {
	instant := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc)
	wanted := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.UTC)
	shown := time.Date(
		instant.Year(), instant.Month(), instant.Day(), instant.Hour(), instant.Minute(), 0, 0, time.UTC)

	start, end := instant.ZoneBounds()

	switch {
	case shown.After(wanted):
		return start
	case shown.Before(wanted):
		return end
	default:
		return instant
	}
}

// merge joins the stretches that touch or overlap.
func merge(stretches []interval) []interval {
	sort.Slice(stretches, func(i, j int) bool { return stretches[i].from.Before(stretches[j].from) })

	merged := make([]interval, 0, len(stretches))

	for i := range stretches {
		stretch := &stretches[i]
		last := len(merged) - 1

		switch {
		case last < 0 || stretch.from.After(merged[last].to):
			merged = append(merged, *stretch)
		case stretch.to.After(merged[last].to):
			merged[last].to = stretch.to
		}
	}

	return merged
}
