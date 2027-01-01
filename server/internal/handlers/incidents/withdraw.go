package incidents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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
	incident, err := s.db.FindActiveIncidentByCheckUID(ctx, check.UID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && incident == nil) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("find active incident: %w", err)
	}

	if onsetResult(incident) != onsetResultUID {
		return nil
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

// onsetResult is the uid of the result that opened an incident, or that
// reopened it last.
func onsetResult(incident *models.Incident) string {
	for _, key := range []string{lastFailureDetailsKey, firstResultDetailsKey} {
		if snapshot, ok := incident.Details[key].(map[string]any); ok {
			uid, _ := snapshot[snapshotKeyResultUID].(string)

			return uid
		}
	}

	return ""
}
