package oncall

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// maxHandoffs bounds the walk from the start of a schedule to an instant:
// ~547 years of daily handoffs, ~3,800 years of weekly ones.
const maxHandoffs = 200_000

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
// is kept, so a caller that moves forward in time does not walk again.
func (s *Schedule) periodAt(instant time.Time) (period, error) {
	hour, minute, err := ParseClock(s.Model.HandoffTime)
	if err != nil {
		return period{}, err
	}

	loc, err := s.location()
	if err != nil {
		return period{}, err
	}

	turn := s.turn
	if turn.end.IsZero() || instant.Before(turn.start) {
		start := s.Model.StartAt.In(loc)
		turn = period{start: start, end: s.handoffAfter(start, hour, minute, loc)}
	}

	for range maxHandoffs {
		if turn.end.After(instant) {
			s.turn = turn

			return turn, nil
		}

		counts, err := s.counts(turn)
		if err != nil {
			return period{}, err
		}

		index := turn.index
		if counts {
			index++
		}

		turn = period{start: turn.end, end: s.handoffAfter(turn.end, hour, minute, loc), index: index}
	}

	return period{}, ErrRotationOutOfBounds
}

// counts tells whether a turn moves the rotation on. A day without any active
// time does not: over weekdays, 2 of 7 people would never be on call.
func (s *Schedule) counts(turn period) (bool, error) {
	if s.Model.ActiveHours == nil || s.Model.RotationType != models.RotationTypeDaily {
		return true, nil
	}

	return s.worksBetween(turn.start, turn.end)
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
			next = next.AddDate(0, 0, 1)
		}

		return next
	case models.RotationTypeWeekly:
		target := time.Monday
		if weekday != nil {
			target = mondayBased(*weekday)
		}

		next := time.Date(current.Year(), current.Month(), current.Day(), hour, minute, 0, 0, loc)
		for next.Weekday() != target || !next.After(current) {
			next = next.AddDate(0, 0, 1)
		}

		return next
	}

	return current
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
