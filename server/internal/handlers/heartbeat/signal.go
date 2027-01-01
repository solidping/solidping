package heartbeat

import (
	"context"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeatschedule"
	"github.com/fclairamb/solidping/server/internal/resultinvert"
)

// saveBeat stores a beat and records it as the last one of its check, in one
// transaction that holds the row of the check (spec 2027-01-01-07). With a cron
// or a grace time it also moves the awaited occurrence, so an evaluation that
// runs at the same time sees the beat or is seen by it. It returns the uids of
// the missed rows that the beat proved wrong, which are gone.
func (s *Service) saveBeat(ctx context.Context, result *models.Result) ([]string, error) {
	status := int(resultinvert.RawStatus(result))

	var retracted []string

	err := db.WithHeartbeatLock(ctx, s.db.DB(), result.CheckUID,
		func(ctx context.Context, tx bun.Tx, live *models.Check) error {
			if live != nil && live.HeartbeatByDeadline() && live.Enabled {
				var err error
				retracted, err = saveScheduledBeat(ctx, tx, live, result, models.ResultStatus(status))

				return err
			}

			if live == nil || live.BeatIsOld(result.PeriodStart) {
				return db.InsertResult(ctx, tx, result)
			}

			state := live.HeartbeatState
			state.LastBeatAt, state.LastBeatStatus = &result.PeriodStart, &status

			if err := db.SetHeartbeatState(ctx, tx, live.UID, &state); err != nil {
				return err
			}

			return db.InsertResult(ctx, tx, result)
		})

	return retracted, err
}

func saveScheduledBeat(
	ctx context.Context, tx bun.Tx, live *models.Check, result *models.Result, status models.ResultStatus,
) ([]string, error) {
	sched, err := heartbeatschedule.For(live)
	if err != nil {
		return nil, err
	}

	state, answered := sched.Signal(live.HeartbeatState, result.PeriodStart, status)

	retracted, err := retractMissed(ctx, tx, live, result.PeriodStart,
		func(missed *models.Result) bool {
			retraction := sched.Retract(live.HeartbeatState, missed, result.PeriodStart, status)
			if retraction == nil {
				return false
			}

			answered = retraction.Answered
			if retraction.State != nil {
				state = *retraction.State
			}

			return true
		})
	if err != nil {
		return nil, err
	}

	if answered != nil {
		result.Output[heartbeatschedule.KeyExpectedAt] = answered.Format(time.RFC3339)
	}

	if err := db.SetHeartbeatState(ctx, tx, live.UID, &state); err != nil {
		return nil, err
	}

	if err := db.InsertResult(ctx, tx, result); err != nil {
		return nil, err
	}

	deadline := sched.Deadline(&state, result.PeriodStart)
	if deadline.IsZero() {
		return retracted, nil
	}

	return retracted, db.BringPassiveJobForward(ctx, tx, live.UID, deadline, result.PeriodStart)
}

// retractMissed deletes the missed rows written after a beat was received that
// wrong says are false, and returns their uids. There is hardly ever a row to
// look at: only when an evaluation came between the arrival of the beat and its
// record.
func retractMissed(
	ctx context.Context, tx bun.Tx, live *models.Check, receivedAt time.Time, wrong func(*models.Result) bool,
) ([]string, error) {
	evaluations, err := db.EvaluationsSince(ctx, tx, live, receivedAt)
	if err != nil {
		return nil, err
	}

	var uids []string

	for _, evaluation := range evaluations {
		if evaluation.Output[heartbeatschedule.KeyDeadlineAt] != nil && wrong(evaluation) {
			uids = append(uids, evaluation.UID)
		}
	}

	if len(uids) == 0 {
		return nil, nil
	}

	return uids, db.DeleteResults(ctx, tx, live, uids)
}
