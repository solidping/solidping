// Package oncall answers "who is on call at this instant" from loaded data. It
// reads nothing: the same function serves the page that is sent now and every
// slot of a calendar, so the two cannot disagree.
package oncall

import (
	"errors"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Reasons a schedule puts nobody on call.
var (
	ErrScheduleNotFound    = errors.New("on-call schedule not found")
	ErrNoUsers             = errors.New("on-call schedule has no users in the rotation")
	ErrNotYetActive        = errors.New("on-call schedule has not started yet")
	ErrInvalidTimezone     = errors.New("invalid IANA timezone")
	ErrInvalidClock        = errors.New("invalid handoff time, expected HH:MM")
	ErrRotationOutOfBounds = errors.New("rotation index exceeded safety bound")
)

// Schedule is a schedule with what is needed to tell who is on call. It keeps
// where the last answer was found, so it is not safe for concurrent use.
type Schedule struct {
	Model *models.OnCallSchedule
	// Roster is ordered by position.
	Roster []*models.OnCallScheduleUser
	// Overrides are those of the period asked about.
	Overrides []*models.OnCallScheduleOverride
	// Users are the live users of the roster and of the overrides, by UID. One
	// that is missing is deleted: the roster skips it and its override is ignored.
	Users map[string]*models.User

	loc  *time.Location
	turn period
}

// Answer is who is on call at an instant.
type Answer struct {
	User     *models.User
	Schedule *models.OnCallSchedule
	// Override is the one that puts User on call, nil when it is the rotation.
	Override *models.OnCallScheduleOverride
}

// At returns who is on call at instant, and the next instant at which the
// answer may change (zero: never). That instant is also given with an error.
func (s *Schedule) At(instant time.Time) (Answer, time.Time, error) {
	if instant.Before(s.Model.StartAt) {
		return Answer{}, s.Model.StartAt, ErrNotYetActive
	}

	override, until := s.overrideAt(instant)
	turn, err := s.periodAt(instant)

	if err == nil {
		until = earliest(until, turn.end)
	}

	if override != nil {
		return Answer{User: s.Users[override.UserUID], Schedule: s.Model, Override: override}, until, nil
	}

	if len(s.Roster) == 0 {
		return Answer{}, until, ErrNoUsers
	}

	if err != nil {
		return Answer{}, until, err
	}

	// A deleted user leaves their turn to the next live one.
	first := int(turn.index % int64(len(s.Roster)))

	for i := range s.Roster {
		if user := s.Users[s.Roster[(first+i)%len(s.Roster)].UserUID]; user != nil {
			return Answer{User: user, Schedule: s.Model}, until, nil
		}
	}

	return Answer{}, until, ErrNoUsers
}

// overrideAt returns the override that applies at instant, if any, and the next
// start or end of one. The latest created wins.
func (s *Schedule) overrideAt(instant time.Time) (*models.OnCallScheduleOverride, time.Time) {
	var (
		winner *models.OnCallScheduleOverride
		until  time.Time
	)

	for _, override := range s.Overrides {
		if s.Users[override.UserUID] == nil {
			continue
		}

		switch {
		case instant.Before(override.StartAt):
			until = earliest(until, override.StartAt)
		case covers(override, instant):
			until = earliest(until, override.EndAt)

			if winner == nil || override.CreatedAt.After(winner.CreatedAt) {
				winner = override
			}
		}
	}

	return winner, until
}

// covers tests whether an override applies at instant t. start is
// inclusive, end is exclusive.
func covers(override *models.OnCallScheduleOverride, instant time.Time) bool {
	return !instant.Before(override.StartAt) && instant.Before(override.EndAt)
}

// earliest returns the first of two instants, where zero means never.
func earliest(left, right time.Time) time.Time {
	if left.IsZero() || (!right.IsZero() && right.Before(left)) {
		return right
	}

	return left
}

// Slot is a stretch of time with one answer.
type Slot struct {
	Answer

	From time.Time
	To   time.Time
}

// Slots cuts [from, until) at each instant where the answer may change: each
// handoff, and each start and end of an override. A handoff always cuts, even
// when the same person follows themself: the iCal event UIDs are built from the
// start of the slots.
func (s *Schedule) Slots(from, until time.Time) ([]Slot, error) {
	var (
		slots  []Slot
		failed error
	)

	for cursor := from; cursor.Before(until); {
		answer, next, err := s.At(cursor)
		if next.IsZero() || next.After(until) {
			next = until
		}

		if err == nil {
			slots = append(slots, Slot{Answer: answer, From: cursor, To: next})
		} else if failed == nil {
			failed = err
		}

		cursor = next
	}

	if len(slots) == 0 {
		return nil, failed
	}

	return slots, nil
}
