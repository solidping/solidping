package oncallschedules

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/oncall"
)

// Resolve returns the user on call for the given schedule at time t: the
// override if there is one, else the rotation, without the deleted users.
func (s *Service) Resolve(ctx context.Context, scheduleUID string, instant time.Time) (*models.User, error) {
	loaded, err := s.load(ctx, scheduleUID, instant, instant)
	if err != nil {
		return nil, err
	}

	answer, _, err := loaded.At(instant)
	if err != nil {
		return nil, err
	}

	return answer.User, nil
}

// IsLookupFailure tells an error of Resolve that comes from a failed read, worth
// retrying, from an answer: the schedule puts nobody on call.
func IsLookupFailure(err error) bool {
	for _, answer := range []error{
		ErrScheduleNotFound, ErrScheduleHasNoUsers, ErrScheduleNotYetActive,
		ErrRotationOutOfBounds, ErrInvalidHandoffTime, ErrInvalidTimezone, sql.ErrNoRows,
	} {
		if errors.Is(err, answer) {
			return false
		}
	}

	return err != nil
}

// Preview returns who is on call over [from, from+window], one slot per handoff
// and per start or end of an override. The dashboard renders them as a calendar;
// the iCal feed turns each one into a VEVENT. It gives the answers of Resolve.
func (s *Service) Preview(
	ctx context.Context, scheduleUID string, from time.Time, window time.Duration,
) ([]oncall.Slot, error) {
	loaded, err := s.load(ctx, scheduleUID, from, from.Add(window))
	if err != nil {
		return nil, err
	}

	if from.Before(loaded.Model.StartAt) {
		from = loaded.Model.StartAt
	}

	return loaded.Slots(from, from.Add(window))
}

// load reads what tells who is on call on a schedule between two instants.
func (s *Service) load(ctx context.Context, scheduleUID string, from, until time.Time) (*oncall.Schedule, error) {
	schedule, err := s.db.GetOnCallSchedule(ctx, "", scheduleUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleNotFound
	}

	if err != nil {
		return nil, err
	}

	roster, err := s.db.ListOnCallScheduleUsers(ctx, schedule.UID)
	if err != nil {
		return nil, err
	}

	// A calendar that is asked before the start of the schedule begins there.
	if from.Before(schedule.StartAt) {
		until = schedule.StartAt.Add(until.Sub(from))
		from = schedule.StartAt
	}

	// The query excludes an override that starts at its upper bound.
	until = until.Add(time.Second)

	overrides, err := s.db.ListOnCallScheduleOverrides(ctx, schedule.UID, &from, &until)
	if err != nil {
		return nil, err
	}

	loaded := &oncall.Schedule{Model: schedule, Roster: roster, Overrides: overrides, Users: map[string]*models.User{}}

	for _, entry := range roster {
		if err := s.loadUser(ctx, loaded.Users, entry.UserUID); err != nil {
			return nil, fmt.Errorf("load roster user: %w", err)
		}
	}

	for _, override := range overrides {
		if err := s.loadUser(ctx, loaded.Users, override.UserUID); err != nil {
			return nil, fmt.Errorf("load override user: %w", err)
		}
	}

	return loaded, nil
}

// loadUser adds a user to the live ones, once. A deleted user is left out.
func (s *Service) loadUser(ctx context.Context, users map[string]*models.User, userUID string) error {
	if users[userUID] != nil {
		return nil
	}

	user, err := s.db.GetUser(ctx, userUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return err
	}

	users[userUID] = user

	return nil
}
