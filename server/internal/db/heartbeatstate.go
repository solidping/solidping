package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Live state of the passive checks (spec 2027-01-01-07). Both engines share
// these queries: they are plain bun.

// WithHeartbeatLock runs decide in a transaction that holds the row of the check,
// with the row as it is now. A signal and an evaluation of the same check
// therefore run one after the other, and the second one decides on what the
// first one wrote. live is nil when the check is deleted.
func WithHeartbeatLock(
	ctx context.Context, idb *bun.DB, checkUID string,
	decide func(ctx context.Context, tx bun.Tx, live *models.Check) error,
) error {
	err := idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// A write, and not SELECT … FOR UPDATE, because it also takes the write
		// lock of SQLite before anything is read.
		if _, err := tx.NewUpdate().
			Model((*models.Check)(nil)).
			Set("last_beat_at = last_beat_at").
			Where("uid = ?", checkUID).
			Exec(ctx); err != nil {
			return fmt.Errorf("lock heartbeat: %w", err)
		}

		live := new(models.Check)

		err := tx.NewSelect().Model(live).Where("uid = ?", checkUID).Where("deleted_at IS NULL").Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return decide(ctx, tx, nil)
		}

		if err != nil {
			return fmt.Errorf("read heartbeat: %w", err)
		}

		return decide(ctx, tx, live)
	})
	if err != nil {
		return fmt.Errorf("heartbeat state: %w", err)
	}

	return nil
}

// SetHeartbeatState writes the live state of a check whose row is held by
// WithHeartbeatLock.
func SetHeartbeatState(ctx context.Context, tx bun.Tx, checkUID string, state *models.HeartbeatState) error {
	if _, err := tx.NewUpdate().
		Model((*models.Check)(nil)).
		Set("expected_at = ?", utcPtr(state.ExpectedAt)).
		Set("last_beat_at = ?", utcPtr(state.LastBeatAt)).
		Set("last_beat_status = ?", state.LastBeatStatus).
		Where("uid = ?", checkUID).
		Exec(ctx); err != nil {
		return fmt.Errorf("write heartbeat state: %w", err)
	}

	return nil
}

// SaveSignal inserts the result of an inbound signal and records it as the last
// one of the check, in one transaction. status is its status before inversion.
// A signal older than the last one is stored and changes nothing else.
func SaveSignal(ctx context.Context, idb *bun.DB, result *models.Result, status int) error {
	return WithHeartbeatLock(ctx, idb, result.CheckUID,
		func(ctx context.Context, tx bun.Tx, live *models.Check) error {
			if live != nil && !live.BeatIsOld(result.PeriodStart) {
				state := live.HeartbeatState
				state.LastBeatAt, state.LastBeatStatus = &result.PeriodStart, &status

				if err := SetHeartbeatState(ctx, tx, live.UID, &state); err != nil {
					return err
				}
			}

			return InsertResult(ctx, tx, result)
		})
}

// InsertResult stores a result row.
func InsertResult(ctx context.Context, idb bun.IDB, result *models.Result) error {
	if _, err := idb.NewInsert().Model(result).Exec(ctx); err != nil {
		return fmt.Errorf("insert result: %w", err)
	}

	return nil
}

// EvaluationsSince returns the raw rows an evaluator wrote for a check after an
// instant, oldest first.
func EvaluationsSince(
	ctx context.Context, idb bun.IDB, check *models.Check, since time.Time,
) ([]*models.Result, error) {
	var rows []*models.Result

	if err := idb.NewSelect().
		Model(&rows).
		Where("organization_uid = ?", check.OrganizationUID).
		Where("check_uid = ?", check.UID).
		Where("period_type = ?", models.PeriodTypeRaw).
		Where("period_start > ?", since.UTC()).
		Where("worker_uid IS NOT NULL").
		Order("period_start ASC").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list evaluations: %w", err)
	}

	return rows, nil
}

// NewestSignalSince returns the newest inbound signal of a check received after
// an instant, nil when there is none. It leaves out the signal exceptUID, those
// received during a maintenance and those whose status is in ignored.
func NewestSignalSince(
	ctx context.Context, idb bun.IDB, check *models.Check, since time.Time, exceptUID string,
	ignored ...models.ResultStatus,
) (*models.Result, error) {
	signal := new(models.Result)

	err := idb.NewSelect().
		Model(signal).
		Where("organization_uid = ?", check.OrganizationUID).
		Where("check_uid = ?", check.UID).
		Where("period_type = ?", models.PeriodTypeRaw).
		Where("period_start > ?", since.UTC()).
		Where("worker_uid IS NULL").
		Where("maintenance = ?", false).
		Where("CAST(uid AS text) <> ?", exceptUID).
		Where("status NOT IN (?)", bun.List(ignored)).
		Order("period_start DESC").
		Limit(1).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // documented "no such signal" answer
	}

	if err != nil {
		return nil, fmt.Errorf("find the newest signal: %w", err)
	}

	return signal, nil
}

// DeleteResults deletes raw rows of a check.
func DeleteResults(ctx context.Context, idb bun.IDB, check *models.Check, uids []string) error {
	if _, err := idb.NewDelete().
		Model((*models.Result)(nil)).
		Where("organization_uid = ?", check.OrganizationUID).
		Where("check_uid = ?", check.UID).
		Where("period_type = ?", models.PeriodTypeRaw).
		Where("uid IN (?)", bun.List(uids)).
		Exec(ctx); err != nil {
		return fmt.Errorf("delete results: %w", err)
	}

	return nil
}

// FillLastSignal records the newest raw signal of a check that has none
// recorded yet. It never replaces one.
func FillLastSignal(ctx context.Context, idb bun.IDB, checkUID string, signalAt time.Time, status int) error {
	if _, err := idb.NewUpdate().
		Model((*models.Check)(nil)).
		Set("last_beat_at = ?", signalAt.UTC()).
		Set("last_beat_status = ?", status).
		Where("uid = ?", checkUID).
		Where("last_beat_at IS NULL").
		Exec(ctx); err != nil {
		return fmt.Errorf("fill last signal: %w", err)
	}

	return nil
}

// BringPassiveJobForward makes the job of a passive check run at dueAt at the
// latest. When the evaluator holds the job, its release would overwrite the
// schedule: dueAt is parked on the row, and the release uses it.
func BringPassiveJobForward(ctx context.Context, tx bun.Tx, checkUID string, dueAt, now time.Time) error {
	if _, err := tx.NewUpdate().
		Model((*models.CheckJob)(nil)).
		Set("scheduled_at = ?", dueAt).
		Set("effective_scheduled_at = ?", dueAt).
		Where("check_uid = ?", checkUID).
		Where("scheduled_at > ?", dueAt).
		Where("(lease_expires_at IS NULL OR lease_expires_at < ?)", now).
		Exec(ctx); err != nil {
		return fmt.Errorf("bring passive job forward: %w", err)
	}

	if _, err := tx.NewUpdate().
		Model((*models.CheckJob)(nil)).
		Set("run_requested_at = ?", dueAt).
		Where("check_uid = ?", checkUID).
		Where("lease_expires_at >= ?", now).
		Exec(ctx); err != nil {
		return fmt.Errorf("park passive job schedule: %w", err)
	}

	return nil
}

// ApplyHeartbeatUpdate sets the heartbeat columns of a check update. Turning a
// check on or off forgets the awaited occurrence: the first evaluation after
// that computes it from then.
func ApplyHeartbeatUpdate(query *bun.UpdateQuery, update *models.CheckUpdate) *bun.UpdateQuery {
	if settings := update.Heartbeat; settings != nil {
		query = query.
			Set("cron_expression = ?", settings.CronExpression).
			Set("cron_timezone = ?", settings.CronTimezone).
			Set("grace_seconds = ?", settings.GraceSeconds).
			Set("max_run_seconds = ?", settings.MaxRunSeconds)

		if settings.Reschedule {
			return query.Set("expected_at = ?", utcPtr(settings.ExpectedAt))
		}
	}

	if update.Enabled != nil {
		return query.Set("expected_at = CASE WHEN enabled = ? THEN expected_at END", *update.Enabled)
	}

	return query
}

func utcPtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}

	utc := value.UTC()

	return &utc
}
