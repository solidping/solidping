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

// Resolve returns the user on call for the given schedule at time t. See Answer.
func (s *Service) Resolve(ctx context.Context, scheduleUID string, instant time.Time) (*models.User, error) {
	answer, err := s.Answer(ctx, scheduleUID, instant)
	if err != nil {
		return nil, err
	}

	return answer.User, nil
}

// Answer returns who is on call at time t and through which schedule. Inside the
// hours of the schedule, it is the override if there is one, else the rotation,
// without the deleted users. Outside them, the next schedule is asked. Nobody at
// all because of the hours is an oncall.OutsideHoursError.
func (s *Service) Answer(ctx context.Context, scheduleUID string, instant time.Time) (oncall.Answer, error) {
	head, err := s.getSchedule(ctx, scheduleUID)
	if err != nil {
		return oncall.Answer{}, err
	}

	chain, err := s.loadChain(ctx, head, nil, instant, instant)
	if err != nil {
		return oncall.Answer{}, err
	}

	answer, _, err := chain.At(instant)

	return answer, err
}

// IsLookupFailure tells an error of Resolve that comes from a failed read, worth
// retrying, from an answer: the schedule puts nobody on call.
func IsLookupFailure(err error) bool {
	for _, answer := range []error{
		ErrScheduleNotFound, ErrScheduleHasNoUsers, ErrScheduleNotYetActive,
		ErrRotationOutOfBounds, ErrInvalidHandoffTime, ErrInvalidTimezone, oncall.ErrInvalidHours, sql.ErrNoRows,
	} {
		if errors.Is(err, answer) {
			return false
		}
	}

	var outside *oncall.OutsideHoursError

	return err != nil && !errors.As(err, &outside)
}

// Preview returns who is on call over [from, from+window], one slot per handoff
// and per start or end of an override or of the hours. The dashboard renders them
// as a calendar; the iCal feed turns each one into a VEVENT. It gives the answers
// of Resolve.
func (s *Service) Preview(
	ctx context.Context, scheduleUID string, from time.Time, window time.Duration,
) ([]oncall.Slot, error) {
	head, err := s.getSchedule(ctx, scheduleUID)
	if err != nil {
		return nil, err
	}

	return s.preview(ctx, head, nil, from, window)
}

// PreviewDraft is Preview for a schedule that is not saved, checked like a new
// one. uid names the schedule being edited, if any, whose overrides then count.
func (s *Service) PreviewDraft(
	ctx context.Context, uid string, input *CreateScheduleInput, from time.Time, window time.Duration,
) ([]oncall.Slot, error) {
	if uid != "" {
		if _, err := s.GetScheduleByUID(ctx, input.OrganizationUID, uid); err != nil {
			return nil, err
		}
	}

	draft, err := s.buildSchedule(ctx, uid, input)
	if err != nil {
		return nil, err
	}

	roster := make([]*models.OnCallScheduleUser, 0, len(input.UserUIDs))
	for position, userUID := range input.UserUIDs {
		roster = append(roster, models.NewOnCallScheduleUser(draft.UID, userUID, position))
	}

	return s.preview(ctx, draft, roster, from, window)
}

func (s *Service) preview(
	ctx context.Context, head *models.OnCallSchedule, roster []*models.OnCallScheduleUser,
	from time.Time, window time.Duration,
) ([]oncall.Slot, error) {
	// A calendar that is asked before the start of the schedule begins there.
	if from.Before(head.StartAt) {
		from = head.StartAt
	}

	chain, err := s.loadChain(ctx, head, roster, from, from.Add(window))
	if err != nil {
		return nil, err
	}

	return chain.Slots(from, from.Add(window))
}

func (s *Service) getSchedule(ctx context.Context, scheduleUID string) (*models.OnCallSchedule, error) {
	schedule, err := s.db.GetOnCallSchedule(ctx, "", scheduleUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleNotFound
	}

	return schedule, err
}

// follow returns a schedule and the ones that take over from it.
func (s *Service) follow(
	ctx context.Context, head *models.OnCallSchedule,
) (chain []*models.OnCallSchedule, missing bool, err error) {
	return oncall.Follow(head, func(uid string) (*models.OnCallSchedule, error) {
		next, err := s.getSchedule(ctx, uid)
		if errors.Is(err, ErrScheduleNotFound) {
			return nil, nil //nolint:nilnil // the contract of Follow for a deleted schedule
		}

		return next, err
	})
}

// openingHorizon is how far past the window the overrides are read: whoever is
// outside the hours is told whether somebody answers at the next opening.
const openingHorizon = 15 * 24 * time.Hour

// loadChain reads what tells who is on call on a schedule, and on the ones that
// take over from it, between two instants. A roster that is given replaces the
// saved one of the head.
func (s *Service) loadChain(
	ctx context.Context, head *models.OnCallSchedule, roster []*models.OnCallScheduleUser, from, until time.Time,
) (*oncall.Chain, error) {
	schedules, missing, err := s.follow(ctx, head)
	if err != nil {
		return nil, err
	}

	// The query excludes an override that starts at its upper bound.
	until = until.Add(time.Second)
	if head.ActiveHours != nil {
		until = until.Add(openingHorizon)
	}

	chain := &oncall.Chain{Missing: missing}
	users := map[string]*models.User{}

	for i, schedule := range schedules {
		link := &oncall.Schedule{Model: schedule, Roster: roster, Users: users}

		if i > 0 || roster == nil {
			if link.Roster, err = s.db.ListOnCallScheduleUsers(ctx, schedule.UID); err != nil {
				return nil, err
			}
		}

		if link.Overrides, err = s.db.ListOnCallScheduleOverrides(ctx, schedule.UID, &from, &until); err != nil {
			return nil, err
		}

		for _, entry := range link.Roster {
			if err := s.loadUser(ctx, users, entry.UserUID); err != nil {
				return nil, fmt.Errorf("load roster user: %w", err)
			}
		}

		for _, override := range link.Overrides {
			if err := s.loadUser(ctx, users, override.UserUID); err != nil {
				return nil, fmt.Errorf("load override user: %w", err)
			}
		}

		chain.Links = append(chain.Links, link)
	}

	return chain, nil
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
