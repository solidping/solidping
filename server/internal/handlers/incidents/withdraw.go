package incidents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// WithdrawIncident closes the open incident of a check when its last onset is a
// result that turned out to be wrong: the missed row of a heartbeat that was
// received in time (spec 2027-01-01-07). signal is that heartbeat. It is for a
// signal that closes nothing itself, a run that starts or a warning; the check
// is then up, or in warning, since what said otherwise was wrong.
func (s *Service) WithdrawIncident(
	ctx context.Context, check *models.Check, onsetResultUID string, signal *models.Result,
) error {
	onset, err := s.OpenOnset(ctx, check)
	if err != nil || onset == nil || onset.UID != onsetResultUID {
		return err
	}

	good := *signal
	status := int(models.ResultStatusUp)
	good.Status = &status

	if err = s.processCheckResult(ctx, check, &good); err != nil {
		return err
	}

	if signal.Status != nil && *signal.Status == int(models.ResultStatusWarning) {
		return s.processCheckResult(ctx, check, signal)
	}

	return nil
}

// OpenOnset is the result that opened the open incident of a check, or that
// reopened it last, as the incident keeps it: its uid, time and output. Nil
// when no incident is open.
func (s *Service) OpenOnset(ctx context.Context, check *models.Check) (*models.Result, error) {
	incident, err := s.db.FindActiveIncidentByCheckUID(ctx, check.UID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && incident == nil) {
		return nil, nil //nolint:nilnil // documented "no open incident" answer
	}

	if err != nil {
		return nil, fmt.Errorf("find active incident: %w", err)
	}

	onset := &models.Result{OrganizationUID: check.OrganizationUID, CheckUID: check.UID}

	for _, key := range []string{lastFailureDetailsKey, firstResultDetailsKey} {
		if snapshot, ok := incident.Details[key].(map[string]any); ok {
			onset.UID, _ = snapshot[snapshotKeyResultUID].(string)
			onset.Output, _ = snapshot[snapshotKeyOutput].(map[string]any)

			startedAt, _ := snapshot[snapshotKeyPeriodStart].(string)
			onset.PeriodStart, _ = time.Parse(time.RFC3339Nano, startedAt)

			break
		}
	}

	return onset, nil
}
