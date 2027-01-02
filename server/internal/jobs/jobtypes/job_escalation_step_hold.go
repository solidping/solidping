package jobtypes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
)

// EscalationHold is a page that waits for a schedule to open. It carries all it
// needs to page: saving a policy replaces its steps, and the page must survive
// that.
type EscalationHold struct {
	// TargetUID is the target row of the policy. One page waits per incident
	// and per target.
	TargetUID   string `json:"targetUid"`
	ScheduleUID string `json:"scheduleUid"`
	// SeverityUID is the severity of the step, if any.
	SeverityUID string    `json:"severityUid,omitempty"`
	HeldAt      time.Time `json:"heldAt"`
	// OpensAt is the opening it waits for. The job is due then, or a little
	// later when another page of the incident waits for the same opening.
	OpensAt time.Time `json:"opensAt"`
}

// reasonScheduleResolveFailed is the reason of a schedule that answers nobody.
const reasonScheduleResolveFailed = "schedule_resolve_failed"

// auditStepUID is the step the audit rows of this run reference, nil when a
// held page outlived it: the column is a foreign key.
func (r *EscalationStepJobRun) auditStepUID() *string {
	if r.stepGone {
		return nil
	}

	stepUID := r.config.StepUID

	return &stepUID
}

// runHold pages the schedule a page waited for. Everything is checked again:
// the incident, then who is on call. The step and the policy only complete the
// timeline event, they may be gone.
func (r *EscalationStepJobRun) runHold(ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger) error {
	if jctx.OrganizationUID == nil {
		return fmt.Errorf("%w: a held page needs an organization", ErrIncidentNotFound)
	}

	orgUID := *jctx.OrganizationUID

	incident, err := jctx.DBService.GetIncident(ctx, orgUID, r.config.IncidentUID)
	if err != nil {
		return retryFailedLoad(fmt.Errorf("%w: %w", ErrIncidentNotFound, err))
	}

	if !incidentNeedsPaging(incident, mentionResolveTime(jctx)) {
		log.InfoContext(ctx, "held page skipped, incident already handled")

		return nil
	}

	step, err := jctx.DBService.GetEscalationPolicyStep(ctx, r.config.StepUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return retryFailedLoad(fmt.Errorf("load escalation step: %w", err))
	}

	r.stepGone = err != nil
	if r.stepGone {
		step = nil
	}

	policy, err := jctx.DBService.GetEscalationPolicy(ctx, orgUID, r.config.PolicyUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return retryFailedLoad(fmt.Errorf("load policy %s: %w", r.config.PolicyUID, err))
	}

	hold := r.config.Hold
	target := &models.EscalationPolicyTarget{
		UID:        hold.TargetUID,
		StepUID:    r.config.StepUID,
		TargetType: models.EscalationTargetSchedule,
		TargetUID:  &hold.ScheduleUID,
	}

	stats := r.fanOutWithSeverity(ctx, jctx, log, incident, []*models.EscalationPolicyTarget{target},
		r.resolveSeverityChannels(ctx, jctx, log, &hold.SeverityUID, orgUID))

	if len(stats.LookupFailed) == 0 && stats.Waiting == 0 {
		r.emitEscalatedEvent(ctx, jctx, log, incident, policy, step, 1, &stats)
	}

	return r.retryUnfinished(stats.LookupFailed, nil)
}

// recordHeldScheduleGone records that the schedule a page waited for was
// deleted: nobody can be paged any more.
func (r *EscalationStepJobRun) recordHeldScheduleGone(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger, incident *models.Incident,
) {
	log.WarnContext(ctx, "the schedule of a held page is gone", "scheduleUid", r.config.Hold.ScheduleUID)
	r.emitEscalationFailed(ctx, jctx, incident, reasonScheduleResolveFailed, "the schedule was deleted")
	r.auditSkip(ctx, jctx, log, incident,
		models.IncidentNotificationSourceEscalationSchedule, reasonScheduleResolveFailed)
}

// holdOrRetry makes the page of a schedule wait for its opening. A page that
// could not be queued is like a target that could not be read.
func (r *EscalationStepJobRun) holdOrRetry(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, target *models.EscalationPolicyTarget, schedule *models.OnCallSchedule,
	filter map[string]bool, opensAt time.Time, stats *fanOutStats,
) {
	if err := r.holdTarget(ctx, jctx, log, incident, target, schedule, opensAt); err != nil {
		r.handleFailedLookup(ctx, jctx, log, incident, target, filter, err, stats)

		return
	}

	stats.Waiting++
}

// holdTarget queues the page of a schedule that has nobody on call before
// opensAt. It adds nothing when a page already waits for the same target of the
// policy, which a repeat reaches again.
func (r *EscalationStepJobRun) holdTarget(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, target *models.EscalationPolicyTarget, schedule *models.OnCallSchedule,
	opensAt time.Time,
) error {
	pending, err := pendingHolds(ctx, jctx.Services.Jobs, incident.UID)
	if err != nil {
		return err
	}

	now := mentionResolveTime(jctx)
	firstHeldAt := now

	for _, hold := range pending {
		if hold.TargetUID == target.UID {
			log.InfoContext(ctx, "a page already waits for this schedule", "scheduleUid", schedule.UID)

			return nil
		}

		if hold.OpensAt.Equal(opensAt) && hold.HeldAt.Before(firstHeldAt) {
			firstHeldAt = hold.HeldAt
		}
	}

	dueAt := opensAt
	severityUID := r.stepSeverityUID

	if r.config.Hold == nil {
		// Two steps that wait for the same opening keep their distance, so
		// that an acknowledgment of the first still stops the second.
		dueAt = opensAt.Add(now.Sub(firstHeldAt))
	} else {
		severityUID = r.config.Hold.SeverityUID
	}

	cfg, err := json.Marshal(EscalationStepJobConfig{
		IncidentUID: incident.UID,
		StepUID:     r.config.StepUID,
		PolicyUID:   r.config.PolicyUID,
		RepeatIndex: r.config.RepeatIndex,
		Hold: &EscalationHold{
			TargetUID: target.UID, ScheduleUID: schedule.UID, SeverityUID: severityUID,
			HeldAt: now, OpensAt: opensAt,
		},
	})
	if err != nil {
		return fmt.Errorf("marshal held page config: %w", err)
	}

	if _, err := jctx.Services.Jobs.CreateJob(ctx, incident.OrganizationUID,
		string(jobdef.JobTypeEscalationStep), cfg, &jobsvc.JobOptions{ScheduledAt: &dueAt}); err != nil {
		return fmt.Errorf("queue held page: %w", err)
	}

	log.InfoContext(ctx, "nobody on call outside the hours, the page waits",
		"scheduleUid", schedule.UID, "until", dueAt)
	r.emitWaiting(ctx, jctx, log, incident, schedule, dueAt)

	return nil
}

// pendingHolds lists the pages of an incident that wait for an opening.
func pendingHolds(ctx context.Context, jobs jobsvc.Service, incidentUID string) ([]*EscalationHold, error) {
	rows, err := jobs.ListForIncident(ctx, incidentUID, string(jobdef.JobTypeEscalationStep))
	if err != nil {
		return nil, fmt.Errorf("list held pages: %w", err)
	}

	var holds []*EscalationHold

	for _, row := range rows {
		if row.Status != models.JobStatusPending || row.DeletedAt != nil || row.Config["hold"] == nil {
			continue
		}

		raw, err := json.Marshal(row.Config)
		if err != nil {
			return nil, fmt.Errorf("read held page %s: %w", row.UID, err)
		}

		var cfg EscalationStepJobConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("read held page %s: %w", row.UID, err)
		}

		holds = append(holds, cfg.Hold)
	}

	return holds, nil
}

// emitWaiting records on the timeline that a page waits, and until when.
func (r *EscalationStepJobRun) emitWaiting(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, schedule *models.OnCallSchedule, until time.Time,
) {
	event := models.NewEvent(incident.OrganizationUID, models.EventTypeIncidentEscalationWaiting, models.ActorTypeSystem)
	event.IncidentUID = &incident.UID
	event.CheckUID = incident.OptionalCheckUID()
	event.Payload = models.JSONMap{
		"step_uid":      r.config.StepUID,
		"repeat_index":  r.config.RepeatIndex,
		"schedule_uid":  schedule.UID,
		"schedule_name": schedule.Name,
		"timezone":      schedule.Timezone,
		"waits_until":   until.UTC().Format(time.RFC3339),
	}

	check, err := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID)
	if err == nil && check != nil {
		event.Payload["check_slug"] = check.Slug
		event.Payload["check_name"] = check.Name
	}

	if err := jctx.DBService.CreateEvent(ctx, event); err != nil {
		log.WarnContext(ctx, "failed to record the waiting page", "error", err)
	}
}
