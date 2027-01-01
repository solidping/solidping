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
// runs at the same time sees the beat or is seen by it.
func (s *Service) saveBeat(ctx context.Context, result *models.Result) error {
	status := int(resultinvert.RawStatus(result))

	return db.WithHeartbeatLock(ctx, s.db.DB(), result.CheckUID,
		func(ctx context.Context, tx bun.Tx, live *models.Check) error {
			if live == nil || live.BeatIsOld(result.PeriodStart) {
				return db.InsertResult(ctx, tx, result)
			}

			if live.HeartbeatByDeadline() && live.Enabled {
				return saveScheduledBeat(ctx, tx, live, result, models.ResultStatus(status))
			}

			state := live.HeartbeatState
			state.LastBeatAt, state.LastBeatStatus = &result.PeriodStart, &status

			if err := db.SetHeartbeatState(ctx, tx, live.UID, &state); err != nil {
				return err
			}

			return db.InsertResult(ctx, tx, result)
		})
}

func saveScheduledBeat(
	ctx context.Context, tx bun.Tx, live *models.Check, result *models.Result, status models.ResultStatus,
) error {
	sched, err := heartbeatschedule.For(live)
	if err != nil {
		return err
	}

	state, answered := sched.Signal(live.HeartbeatState, result.PeriodStart, status)
	if answered != nil {
		result.Output[heartbeatschedule.KeyExpectedAt] = answered.Format(time.RFC3339)
	}

	if err := db.SetHeartbeatState(ctx, tx, live.UID, &state); err != nil {
		return err
	}

	if err := db.InsertResult(ctx, tx, result); err != nil {
		return err
	}

	deadline := sched.Deadline(&state, result.PeriodStart)
	if deadline.IsZero() {
		return nil
	}

	return db.BringPassiveJobForward(ctx, tx, live.UID, deadline, result.PeriodStart)
}
