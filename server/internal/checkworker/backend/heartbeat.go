package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeatschedule"
	"github.com/fclairamb/solidping/server/internal/resultinvert"
)

// HeartbeatEvaluator is what the evaluation of a heartbeat needs on top of
// WorkerBackend (spec 2027-01-01-07). Like PrivateLocationReader it is not part
// of it: only the jobs node evaluates passive checks.
type HeartbeatEvaluator interface {
	// EvaluateDeadline evaluates a heartbeat with a cron or a grace time at now,
	// writes what it finds and releases the job at the next deadline.
	EvaluateDeadline(ctx context.Context, job *models.CheckJob, workerUID string, now time.Time) error
	// FillLastSignal records the newest raw signal of a check that has none
	// recorded yet.
	FillLastSignal(ctx context.Context, checkUID string, signalAt time.Time, status int) error
}

// FillLastSignal implements HeartbeatEvaluator.
func (b *DirectBackend) FillLastSignal(
	ctx context.Context, checkUID string, signalAt time.Time, status int,
) error {
	return db.FillLastSignal(ctx, b.dbService.DB(), checkUID, signalAt, status)
}

// EvaluateDeadline implements HeartbeatEvaluator.
//
// The decision, the missed row, the next awaited occurrence and, when nothing
// is overdue, the release are one transaction that holds the row of the check:
// a signal is recorded either before it, and it counts, or after it. The
// incident follows, outside of the transaction. A crash in between leaves the
// job leased: the next claim finds the row without its incident and resumes
// there.
func (b *DirectBackend) EvaluateDeadline(
	ctx context.Context, job *models.CheckJob, workerUID string, now time.Time,
) error {
	if err := b.resumeDeadline(ctx, job); err != nil {
		return err
	}

	// Read before the transaction: it goes through another connection.
	maintenance := &models.Result{CheckUID: job.CheckUID}
	b.tagResultMaintenance(ctx, maintenance)

	var (
		check  *models.Check
		missed *models.Result
		dueAt  time.Time
	)

	err := db.WithHeartbeatLock(ctx, b.dbService.DB(), job.CheckUID,
		func(ctx context.Context, tx bun.Tx, live *models.Check) error {
			check, missed, dueAt = live, nil, now

			// Deleted, or edited since the claim: the next claim has its new rules.
			if live == nil || !live.HeartbeatByDeadline() {
				return b.releaseIn(ctx, tx, job, workerUID, dueAt)
			}

			var err error
			if missed, dueAt, err = evaluateLive(ctx, tx, live, workerUID, maintenance.Maintenance, now); err != nil {
				return err
			}

			if missed != nil {
				return nil
			}

			return b.releaseIn(ctx, tx, job, workerUID, dueAt)
		})
	if err != nil || missed == nil {
		return err
	}

	job.Check = check
	if err = b.settleMissed(ctx, job, missed); err != nil {
		slog.WarnContext(ctx, "Failed to process a missed heartbeat for incidents",
			"error", err, "check_uid", job.CheckUID)
	}

	return b.releaseAfterResult(ctx, job, workerUID, &SubmitResultRequest{NextScheduledAt: dueAt})
}

func (b *DirectBackend) releaseIn(
	ctx context.Context, tx bun.Tx, job *models.CheckJob, workerUID string, dueAt time.Time,
) error {
	err := b.checkJobSvc.WithTx(tx).ReleaseLease(ctx, checkjobsvc.LeaseOf(job, workerUID), dueAt)
	if errors.Is(err, checkjobsvc.ErrJobGone) {
		return nil
	}

	return err
}

// evaluateLive decides on the row held by the transaction and writes the
// outcome. It returns the row of what is overdue, nil when nothing is, and the
// next deadline.
func evaluateLive(
	ctx context.Context, tx bun.Tx, live *models.Check, workerUID string, inMaintenance bool, now time.Time,
) (*models.Result, time.Time, error) {
	sched, err := heartbeatschedule.For(live)
	if err != nil {
		return nil, now, fmt.Errorf("read the schedule: %w", err)
	}

	evaluation, err := sched.Evaluate(live.HeartbeatState, live.LastResultAt, now)
	if err != nil {
		return nil, now, fmt.Errorf("evaluate the schedule: %w", err)
	}

	if err = db.SetHeartbeatState(ctx, tx, live.UID, &evaluation.State); err != nil {
		return nil, now, err
	}

	if evaluation.Overdue == nil {
		return nil, evaluation.DueAt, nil
	}

	output := sched.Output(evaluation.Overdue, &live.HeartbeatState)
	if err = linkLastSignal(ctx, tx, live, output); err != nil {
		return nil, now, err
	}

	missed, err := missedRow(live, workerUID, evaluation.Overdue.Status, output, now)
	if err != nil {
		return nil, now, err
	}

	missed.Maintenance = inMaintenance

	if err = db.InsertResult(ctx, tx, missed); err != nil {
		return nil, now, err
	}

	return missed, evaluation.DueAt, nil
}

// linkLastSignal points at the raw row of the last signal while it exists.
func linkLastSignal(ctx context.Context, tx bun.Tx, live *models.Check, output map[string]any) error {
	if live.LastBeatAt == nil {
		return nil
	}

	var uid string

	err := tx.NewSelect().Model((*models.Result)(nil)).Column("uid").
		Where("organization_uid = ?", live.OrganizationUID).
		Where("check_uid = ?", live.UID).
		Where("period_type = ?", models.PeriodTypeRaw).
		Where("period_start = ?", *live.LastBeatAt).
		Limit(1).
		Scan(ctx, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("find the row of the last signal: %w", err)
	}

	output[heartbeatschedule.KeyLastSignalResultUID] = uid

	return nil
}

func missedRow(
	check *models.Check, workerUID string, resultStatus models.ResultStatus, output map[string]any, now time.Time,
) (*models.Result, error) {
	resultUID, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("failed to generate result UID: %w", err)
	}

	status := int(resultStatus)
	duration := float32(0)

	result := &models.Result{
		UID: resultUID.String(), OrganizationUID: check.OrganizationUID, CheckUID: check.UID,
		PeriodType: models.PeriodTypeRaw, PeriodStart: now, WorkerUID: &workerUID,
		Status: &status, Duration: &duration, Metrics: models.JSONMap{}, Output: output, CreatedAt: now,
	}

	resultinvert.ApplyInverted(check, result)

	return result, nil
}

// resumeDeadline finishes an evaluation that was cut short after its
// transaction. checks.last_result_at tells whether the incident of its row was
// processed: the incident pipeline is what moves it. When it was, a signal
// received meanwhile may still have found no incident to close.
func (b *DirectBackend) resumeDeadline(ctx context.Context, job *models.CheckJob) error {
	newest, err := b.LastEvaluation(ctx, job.OrganizationUID, job.CheckUID)
	if err != nil {
		return fmt.Errorf("read the newest result: %w", err)
	}

	if newest == nil {
		return nil
	}

	check, err := b.dbService.GetCheck(ctx, job.OrganizationUID, job.CheckUID)
	if err != nil {
		return fmt.Errorf("read the check: %w", err)
	}

	resumed := *job
	resumed.Check = check

	if newest.Output[heartbeatschedule.KeyDeadlineAt] != nil {
		if check.LastResultAt == nil || check.LastResultAt.Before(newest.PeriodStart) {
			err = b.settleMissed(ctx, &resumed, newest)
		} else if check.Status == models.CheckStatusDown {
			err = b.followSignals(ctx, &resumed, newest)
		}

		if err != nil {
			return fmt.Errorf("resume the evaluation: %w", err)
		}

		return nil
	}

	if check.Status != models.CheckStatusDown || newest.Status == nil {
		return nil
	}

	if *newest.Status != int(models.ResultStatusUp) {
		return b.resumeRetracted(ctx, &resumed, newest)
	}

	if !newest.Maintenance {
		b.processIncidents(ctx, &resumed, newest)
	}

	return nil
}

// resumeRetracted closes the incident of a missed row that newest, a signal
// that closes nothing itself, deleted before the incident opened. That row was
// written after the signal arrived: an onset older than the newest row is one
// that the retention deleted.
func (b *DirectBackend) resumeRetracted(ctx context.Context, job *models.CheckJob, newest *models.Result) error {
	onset, err := b.incidentSvc.OpenOnset(ctx, job.Check)
	if err != nil {
		return fmt.Errorf("read the onset of the incident: %w", err)
	}

	if onset == nil || onset.Output[heartbeatschedule.KeyDeadlineAt] == nil ||
		!onset.PeriodStart.After(newest.PeriodStart) {
		return nil
	}

	return b.followSignals(ctx, job, onset)
}

// settleMissed opens the incident of a missed row, then lets a signal recorded
// since the evaluation have the last word: that signal may have been processed
// before the incident was there to close.
//
// A signal received before the deadline deletes the row (heartbeat.saveBeat).
// Then nothing opens, and an incident that opened at that very moment closes.
func (b *DirectBackend) settleMissed(ctx context.Context, job *models.CheckJob, missed *models.Result) error {
	stands, err := b.missedStands(ctx, missed)
	if err != nil || !stands {
		return err
	}

	if err = b.incidentSvc.ProcessCheckResult(ctx, job.Check, missed); err != nil {
		return fmt.Errorf("process the missed row: %w", err)
	}

	return b.followSignals(ctx, job, missed)
}

// followSignals gives the signals recorded since a missed row the last word on
// its incident. Those that decide do; a run that starts and a warning only
// close the incident when they deleted the row.
func (b *DirectBackend) followSignals(ctx context.Context, job *models.CheckJob, missed *models.Result) error {
	since, knownUID := heartbeatschedule.KnownSignal(missed)

	decided, err := b.incidentSvc.FollowSignals(ctx, job.Check, since, knownUID)
	if err != nil || decided {
		return err
	}

	stands, err := b.missedStands(ctx, missed)
	if err != nil || stands {
		return err
	}

	signal, err := b.signalSince(ctx, job, missed)
	if err != nil || signal == nil {
		return err
	}

	if err = b.incidentSvc.WithdrawIncident(ctx, job.Check, missed.UID, signal); err != nil {
		return fmt.Errorf("withdraw the incident: %w", err)
	}

	// One that decides may have been recorded meanwhile.
	_, err = b.incidentSvc.FollowSignals(ctx, job.Check, since, knownUID)

	return err
}

// missedStands reports whether a missed row is still there.
func (b *DirectBackend) missedStands(ctx context.Context, missed *models.Result) (bool, error) {
	stands, err := b.dbService.DB().NewSelect().
		Model((*models.Result)(nil)).
		Where("organization_uid = ?", missed.OrganizationUID).
		Where("check_uid = ?", missed.CheckUID).
		Where("uid = ?", missed.UID).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("read the missed row: %w", err)
	}

	return stands, nil
}

// signalSince is the newest signal when it was recorded after the evaluation
// that wrote a missed row, nil otherwise. It does not compare times: a signal
// is timed when it arrives, before it is recorded.
func (b *DirectBackend) signalSince(
	ctx context.Context, job *models.CheckJob, missed *models.Result,
) (*models.Result, error) {
	// The check first: a signal recorded between the two reads is then not taken
	// for an older one. It is processed after this, and closes what it has to.
	check, err := b.dbService.GetCheck(ctx, job.OrganizationUID, job.CheckUID)
	if err != nil {
		return nil, fmt.Errorf("read the check: %w", err)
	}

	signals, err := b.LastSignals(ctx, job.OrganizationUID, []string{job.CheckUID})
	if err != nil {
		return nil, fmt.Errorf("read the last signal: %w", err)
	}

	signal := signals[job.CheckUID]
	if !heartbeatschedule.SignalSince(missed, signal, check.LastBeatAt) {
		return nil, nil //nolint:nilnil // documented "no signal since" answer
	}

	return signal, nil
}
