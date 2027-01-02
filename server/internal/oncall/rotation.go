package oncall

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// maxHandoffs bounds the walk from the start of a schedule to an instant:
// ~547 years of daily handoffs, ~3,800 years of weekly ones.
const maxHandoffs = 200_000

// walkCheck is how many handoffs are walked between two looks at the context.
const walkCheck = 256

// offsetMargin is how close to a turn a change of the offset of the zone may move
// its hours. No zone ever changed its offset by more than 24 hours.
const offsetMargin = 25 * time.Hour

// weekdayCount is whether the turns that start on a weekday move the rotation on.
type weekdayCount struct {
	known  bool
	counts bool
}

// period is one turn of the rotation, from a handoff to the next.
type period struct {
	start time.Time
	end   time.Time
	// index counts the turns that came before, without the days off.
	index int64
}

// periodAt returns the turn of the rotation that contains instant. Walking
// handoff by handoff from the start, rather than dividing, is DST-safe: a local
// week across a clock change keeps the handoff at HH:MM local. The last answer
// is kept, so a caller that moves forward in time does not walk again. The walk
// stops with the error of ctx when it ends.
func (s *Schedule) periodAt(ctx context.Context, instant time.Time) (period, error) {
	hour, minute, err := ParseClock(s.Model.HandoffTime)
	if err != nil {
		return period{}, err
	}

	loc, err := s.location()
	if err != nil {
		return period{}, err
	}

	if !s.outOfReach.IsZero() && !instant.Before(s.outOfReach) {
		return period{}, ErrRotationOutOfBounds
	}

	turn := s.turn
	if turn.end.IsZero() || instant.Before(turn.start) {
		start := s.Model.StartAt.In(loc)
		turn = period{start: start, end: s.handoffAfter(start, hour, minute, loc)}
	}

	for step := range maxHandoffs {
		if step%walkCheck == 0 && ctx.Err() != nil {
			return period{}, ctx.Err()
		}

		if turn.end.After(instant) {
			s.turn = turn

			return turn, nil
		}

		counts, err := s.counts(turn, hour, minute)
		if err != nil {
			return period{}, err
		}

		index := turn.index
		if counts {
			index++
		}

		turn = period{start: turn.end, end: s.handoffAfter(turn.end, hour, minute, loc), index: index}
	}

	s.outOfReach = instant

	return period{}, ErrRotationOutOfBounds
}

// counts tells whether a turn moves the rotation on. A day without any active
// time does not: over weekdays, 2 of 7 people would never be on call.
//
// The hours repeat every week, so the answer is worked out once per weekday for
// the ordinary turns, and each time for the others.
func (s *Schedule) counts(turn period, hour, minute int) (bool, error) {
	if s.Model.ActiveHours == nil || s.Model.RotationType != models.RotationTypeDaily {
		return true, nil
	}

	if !ordinary(turn, hour, minute) {
		return s.worksBetween(turn.start, turn.end)
	}

	kept := &s.weekdays[turn.start.Weekday()]
	if !kept.known {
		counts, err := s.worksBetween(turn.start, turn.end)
		if err != nil {
			return false, err
		}

		*kept = weekdayCount{known: true, counts: counts}
	}

	return kept.counts, nil
}

// ordinary tells whether a daily turn goes from the handoff time of a day to the
// one of the next day, away from any change of the offset of the zone. The first
// turn of a schedule starts at any time.
func ordinary(turn period, hour, minute int) bool {
	start := turn.start
	if start.Hour() != hour || start.Minute() != minute || start.Second() != 0 || start.Nanosecond() != 0 {
		return false
	}

	// With one offset all along, 24 hours later is the same time of the next day.
	if turn.end.Sub(start) != 24*time.Hour {
		return false
	}

	since, until := start.ZoneBounds()

	return (since.IsZero() || !start.Add(-offsetMargin).Before(since)) &&
		(until.IsZero() || turn.end.Add(offsetMargin).Before(until))
}

func (s *Schedule) handoffAfter(current time.Time, hour, minute int, loc *time.Location) time.Time {
	return nextHandoff(current, s.Model.RotationType, s.Model.HandoffWeekday, hour, minute, loc)
}

func (s *Schedule) location() (*time.Location, error) {
	if s.loc != nil {
		return s.loc, nil
	}

	loc, err := time.LoadLocation(s.Model.Timezone)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTimezone, err)
	}

	s.loc = loc

	return loc, nil
}

// nextHandoff returns the next handoff strictly after current. Computed in
// local time so DST transitions don't drift the wall-clock handoff.
func nextHandoff(
	current time.Time,
	rotation models.RotationType,
	weekday *int,
	hour, minute int,
	loc *time.Location,
) time.Time {
	switch rotation {
	case models.RotationTypeDaily:
		next := time.Date(current.Year(), current.Month(), current.Day(), hour, minute, 0, 0, loc)
		for !next.After(current) {
			next = dayAfter(next)
		}

		return next
	case models.RotationTypeWeekly:
		target := time.Monday
		if weekday != nil {
			target = mondayBased(*weekday)
		}

		next := time.Date(current.Year(), current.Month(), current.Day(), hour, minute, 0, 0, loc)
		for next.Weekday() != target || !next.After(current) {
			next = dayAfter(next)
		}

		return next
	}

	return current
}

// dayAfter is the same time on the next day. A zone that moves across the date
// line skips a whole day, which time.Date turns back into the day before it: the
// day after that one is then the next.
func dayAfter(instant time.Time) time.Time {
	next := instant.AddDate(0, 0, 1)
	if !next.After(instant) {
		next = instant.AddDate(0, 0, 2)
	}

	return next
}

// mondayBased converts a Mon=0..Sun=6 index to time.Weekday (Sun=0..Sat=6).
func mondayBased(value int) time.Weekday {
	value %= 7
	if value < 0 {
		value += 7
	}

	return time.Weekday((value + 1) % 7)
}

// ParseClock reads a time of day as HH:MM in 24h form.
func ParseClock(value string) (int, int, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, 0, ErrInvalidClock
	}

	hour, err := strconv.Atoi(parts[0])
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, ErrInvalidClock
	}

	minute, err := strconv.Atoi(parts[1])
	if err != nil || minute < 0 || minute > 59 {
		return 0, 0, ErrInvalidClock
	}

	return hour, minute, nil
}
