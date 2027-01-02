package incidents

import (
	"context"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The signals of a heartbeat evaluated by deadline are timed when they arrive
// and may be recorded in another order (spec 2027-01-01-07). The newest one that
// opens or closes an incident is right, whatever the order.

// SignalOvertaken reports whether a newer signal than this one already decides
// on the incident of the check. A run that starts and a warning decide nothing.
func (s *Service) SignalOvertaken(ctx context.Context, check *models.Check, signal *models.Result) (bool, error) {
	newer, err := s.decidingSignal(ctx, check, signal.PeriodStart, signal.UID)

	return newer != nil, err
}

// FollowSignals puts a check in the state its newest signals say, among those
// received after since other than knownUID. It reports whether one of them
// decides on the incident.
func (s *Service) FollowSignals(
	ctx context.Context, check *models.Check, since time.Time, knownUID string,
) (bool, error) {
	newest, err := db.NewestSignalSince(ctx, s.db.DB(), check, since, knownUID,
		models.ResultStatusCreated, models.ResultStatusRunning)
	if err != nil || newest == nil {
		return false, err
	}

	if models.ResultStatus(*newest.Status) != models.ResultStatusWarning {
		return true, s.replaySignal(ctx, check, newest)
	}

	deciding, err := s.decidingSignal(ctx, check, since, knownUID)
	if err != nil {
		return false, err
	}

	if deciding != nil {
		if err = s.replaySignal(ctx, check, deciding); err != nil {
			return true, err
		}
	}

	return deciding != nil, s.ProcessCheckResult(ctx, check, newest)
}

func (s *Service) decidingSignal(
	ctx context.Context, check *models.Check, since time.Time, knownUID string,
) (*models.Result, error) {
	return db.NewestSignalSince(ctx, s.db.DB(), check, since, knownUID,
		models.ResultStatusCreated, models.ResultStatusRunning, models.ResultStatusWarning)
}

// replaySignal processes a signal again. A failure whose incident is open has
// nothing to add: it would count twice.
func (s *Service) replaySignal(ctx context.Context, check *models.Check, signal *models.Result) error {
	if models.ResultStatus(*signal.Status) != models.ResultStatusUp {
		onset, err := s.OpenOnset(ctx, check)
		if err != nil || onset != nil {
			return err
		}
	}

	if err := s.ProcessCheckResult(ctx, check, signal); err != nil {
		return fmt.Errorf("process the newest signal: %w", err)
	}

	return nil
}
