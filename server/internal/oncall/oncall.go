// Package oncall answers "who is on call at this instant" from loaded data. It
// reads nothing: the same function serves the page that is sent now and every
// slot of a calendar, so the two cannot disagree.
package oncall

import (
	"context"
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
	// outOfReach is the first instant the walk is known not to reach.
	outOfReach time.Time
	// weekdays keeps, by the weekday it starts, whether an ordinary turn of a
	// daily rotation has active time. See counts.
	weekdays [7]weekdayCount
	// worked is how many times the hours were worked out.
	worked int
}

// Answer is who is on call at an instant.
type Answer struct {
	User *models.User
	// Schedule is the one of the chain that answers.
	Schedule *models.OnCallSchedule
	// Override is the one that puts User on call, nil when it is the rotation.
	Override *models.OnCallScheduleOverride
}

// answerAt returns who is on call at an instant inside the hours of the
// schedule, and the next instant at which the answer may change (zero: never).
// That instant is also given with an error.
func (s *Schedule) answerAt(ctx context.Context, instant time.Time) (Answer, time.Time, error) {
	override, until := s.overrideAt(instant)
	turn, err := s.periodAt(ctx, instant)

	if err == nil {
		until = earliest(until, turn.end)
	} else if ctx.Err() != nil {
		return Answer{}, until, err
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
