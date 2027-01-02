package jobtypes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/entitlements"
	"github.com/fclairamb/solidping/server/internal/escalationcoverage"
	"github.com/fclairamb/solidping/server/internal/escalationtarget"
	"github.com/fclairamb/solidping/server/internal/heartbeattext"
	"github.com/fclairamb/solidping/server/internal/i18n"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
	"github.com/fclairamb/solidping/server/internal/incidentlinks"
	"github.com/fclairamb/solidping/server/internal/integrations/discord"
	slackclient "github.com/fclairamb/solidping/server/internal/integrations/slack"
	smssvc "github.com/fclairamb/solidping/server/internal/integrations/sms"
	"github.com/fclairamb/solidping/server/internal/integrations/twilio"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/oncall"
	"github.com/fclairamb/solidping/server/internal/webpush"
)

// phoneAckTokenTTL bounds the SMS/voice ack magic-link lifetime (mirrors the
// email ack TTL: 7 days from incident start).
const phoneAckTokenTTL = 7 * 24 * time.Hour

// Escalation step errors.
var (
	// ErrMissingStepUID is returned when the step UID is missing from the
	// job config.
	ErrMissingStepUID = errors.New("stepUid is required")
	// ErrOnCallResolverNotWired is returned when an escalation step with
	// a schedule target fires before the on-call resolver has been wired.
	// In practice this only happens if the server boot order is broken.
	ErrOnCallResolverNotWired = errors.New("on-call resolver not wired")
	// errEmptySlackToken is returned when the Slack access token is empty.
	errEmptySlackToken = errors.New("empty slack access token")
)

// EscalationStepJobConfig configures one fired step of an escalation
// policy. The incidentUid key matches what jobsvc.CancelPendingForIncident
// looks for, so ack/snooze/resolve cancels pending steps automatically.
type EscalationStepJobConfig struct {
	IncidentUID string `json:"incidentUid"`
	StepUID     string `json:"stepUid"`
	// PolicyUID denormalized for telemetry; not strictly required.
	PolicyUID string `json:"policyUid,omitempty"`
	// RepeatIndex is 0 for the first cycle, then 1, 2, ... up to repeat_max.
	RepeatIndex int `json:"repeatIndex"`
	// IsLastStep flags the step that triggers the next-cycle reschedule when
	// repeat_max > 0. Stamped at scheduling time so the job runner doesn't
	// have to re-walk the policy to figure out where it is.
	IsLastStep bool `json:"isLastStep,omitempty"`
	// RetryTargets, set on the retry of a step only, lists the policy target
	// rows whose lookup failed: the other ones were settled by the first
	// attempt and must not be paged again.
	RetryTargets []string `json:"retryTargets,omitempty"`
	// SentContacts carries sentPhones to that retry, so a contact reached
	// through another target of the step is not messaged twice.
	SentContacts []string `json:"sentContacts,omitempty"`
	// NextCycle, set on the retry of a last step only, is the next cycle that an
	// earlier attempt could not queue in full. Without RetryTargets next to it
	// everybody was settled: the retry queues the cycle and pages nobody.
	NextCycle *EscalationNextCycle `json:"nextCycle,omitempty"`
	// Hold is set on a page that waits for a schedule to open. Such a job pages
	// that one schedule, and is never the last step.
	Hold *EscalationHold `json:"hold,omitempty"`
}

// EscalationNextCycle is how far the scheduling of a repeat cycle got.
type EscalationNextCycle struct {
	// StartAt is fixed by the first attempt, so that the steps queued by a
	// retry keep their distance to the ones already queued.
	StartAt time.Time `json:"startAt"`
	// QueuedSteps lists the steps already queued, not to be queued again.
	QueuedSteps []string `json:"queuedSteps,omitempty"`
}

// EscalationStepJobDefinition is the factory for escalation-step jobs.
type EscalationStepJobDefinition struct{}

// Type returns the job type identifier.
func (d *EscalationStepJobDefinition) Type() jobdef.JobType {
	return jobdef.JobTypeEscalationStep
}

// CreateJobRun builds a new escalation-step run instance.
//
//nolint:ireturn // Factory pattern requires interface return
func (d *EscalationStepJobDefinition) CreateJobRun(config json.RawMessage) (jobdef.JobRunner, error) {
	var cfg EscalationStepJobConfig
	if err := json.Unmarshal(config, &cfg); err != nil {
		return nil, fmt.Errorf("parsing escalation step config: %w", err)
	}

	if cfg.IncidentUID == "" {
		return nil, ErrMissingIncidentUID
	}

	if cfg.StepUID == "" {
		return nil, ErrMissingStepUID
	}

	run := &EscalationStepJobRun{config: cfg}

	if len(cfg.SentContacts) > 0 {
		run.sentPhones = make(map[string]bool, len(cfg.SentContacts))
		for _, key := range cfg.SentContacts {
			run.sentPhones[key] = true
		}
	}

	return run, nil
}

// EscalationStepJobRun executes one rung of an escalation policy.
type EscalationStepJobRun struct {
	config EscalationStepJobConfig
	// sentPhones dedupes phone deliveries within a single job run, keyed by
	// "kind:number" — so a user matched via both a user target and all_admins
	// is texted/called at most once per channel per step.
	sentPhones map[string]bool
	// relayRefusing is set once the SMTP relay (or our own send rate limit)
	// refused a mail of this run for its rate: the next mails go straight to
	// the retry job instead of making the relay refuse longer.
	relayRefusing bool
	// attempts counts the deliveries tried or explicitly refused (and audited)
	// in this run, so pageAllAdmins can tell "nothing was tried" apart from
	// "everything failed".
	attempts int
	// stepGone is set when a held page outlived its step: the audit rows cannot
	// reference it any more.
	stepGone bool
	// stepSeverityUID is the severity of the step, carried by a held page.
	stepSeverityUID string
	// discordClientFactory overrides how the Discord bot client is built. Nil in
	// production. A per-run field rather than a package-level seam so the tests
	// that point it at an httptest server stay parallel-safe.
	discordClientFactory func(token string) *discord.BotClient
}

// Run loads the incident, exits if it has been acked/snoozed/resolved
// since scheduling (belt-and-braces — the cancel sweep should already
// have killed this row), resolves the step's targets, fans out to
// notification jobs, and on the last step of a repeat-eligible policy
// schedules the next cycle.
//
// A target whose lookup fails does not hold the others back: they are paged,
// the next cycle is scheduled, and only then does the job ask for a retry,
// which addresses the missing targets alone, plus whatever part of the next
// cycle could not be queued (see retryUnfinished).
func (r *EscalationStepJobRun) Run(ctx context.Context, jctx *jobdef.JobContext) error {
	log := jctx.Logger.With(
		"incidentUid", r.config.IncidentUID,
		"stepUid", r.config.StepUID,
		"repeatIndex", r.config.RepeatIndex,
	)

	if r.config.Hold != nil {
		return r.runHold(ctx, jctx, log)
	}

	step, err := jctx.DBService.GetEscalationPolicyStep(ctx, r.config.StepUID)
	if errors.Is(err, sql.ErrNoRows) {
		// Expected: the policy was edited or deleted while steps of an open
		// incident were still queued. Nothing left to page.
		log.InfoContext(ctx, "escalation step skipped: step no longer exists")

		return nil
	}

	if err != nil {
		return retryFailedLoad(fmt.Errorf("load escalation step: %w", err))
	}

	policy, err := jctx.DBService.GetEscalationPolicy(ctx, "", step.PolicyUID)
	if err != nil {
		return retryFailedLoad(fmt.Errorf("load policy %s: %w", step.PolicyUID, err))
	}

	incident, err := jctx.DBService.GetIncident(ctx, policy.OrganizationUID, r.config.IncidentUID)
	if err != nil {
		return retryFailedLoad(fmt.Errorf("%w: %w", ErrIncidentNotFound, err))
	}

	if !incidentNeedsPaging(incident, mentionResolveTime(jctx)) {
		log.InfoContext(ctx, "escalation step skipped — incident already handled")

		return nil
	}

	lookupFailed, err := r.pageStep(ctx, jctx, log, incident, policy, step)
	if err != nil {
		return err
	}

	var unqueued *EscalationNextCycle

	if r.config.IsLastStep {
		if unqueued, err = r.scheduleNextCycle(ctx, jctx, log, incident, policy); err != nil {
			log.WarnContext(ctx, "failed to schedule next escalation cycle", "error", err)
		}
	}

	return r.retryUnfinished(lookupFailed, unqueued)
}

// pageStep pages the targets this attempt owes and returns the target rows
// that could not be read. An error means that nobody was paged.
func (r *EscalationStepJobRun) pageStep(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, policy *models.EscalationPolicy, step *models.EscalationPolicyStep,
) ([]string, error) {
	if r.config.NextCycle != nil && len(r.config.RetryTargets) == 0 {
		return nil, nil
	}

	targets, err := jctx.DBService.ListEscalationPolicyTargets(ctx, []string{step.UID})
	if err != nil {
		return nil, retryFailedLoad(fmt.Errorf("list targets: %w", err))
	}

	targets = r.targetsOfAttempt(targets)

	// Resolve the severity channel-set, if any. nil means "no severity
	// filter; deliver via the target's own channel(s) as before". An
	// explicit severity narrows: only deliveries whose channel-type is
	// in the severity's channels[] are fired; the rest are skipped with
	// an audit log entry.
	channelFilter := r.resolveSeverityChannels(ctx, jctx, log, step.SeverityUID, policy.OrganizationUID)

	if step.SeverityUID != nil {
		r.stepSeverityUID = *step.SeverityUID
	}

	stats := r.fanOutWithSeverity(ctx, jctx, log, incident, targets, channelFilter)

	// The targets left for the retry are counted by its own event, and the ones
	// that wait by the event of their hold. An attempt that settled nothing has
	// nothing to tell.
	if settled := len(targets) - len(stats.LookupFailed) - stats.Waiting; settled > 0 || len(targets) == 0 {
		r.emitEscalatedEvent(ctx, jctx, log, incident, policy, step, settled, &stats)
	}

	return stats.LookupFailed, nil
}

// errTargetLookupsFailed makes the step job retry the targets it could not
// read. It never carries the cause, which skipTarget and the logs have.
var errTargetLookupsFailed = errors.New("some escalation targets could not be read")

// errNextCycleNotQueued makes the step job retry the scheduling of the next
// cycle. Like errTargetLookupsFailed, it leaves the cause to the logs.
var errNextCycleNotQueued = errors.New("the next escalation cycle could not be queued")

// retryFailedLoad asks for a retry when what the step needs could not be read:
// nobody was paged yet. A row that no longer exists does not come back.
func retryFailedLoad(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return err
	}

	return jobdef.NewRetryableError(err)
}

// targetsOfAttempt narrows the step's targets to the ones a retry still owes.
func (r *EscalationStepJobRun) targetsOfAttempt(
	targets []*models.EscalationPolicyTarget,
) []*models.EscalationPolicyTarget {
	if len(r.config.RetryTargets) == 0 {
		return targets
	}

	return slices.DeleteFunc(targets, func(target *models.EscalationPolicyTarget) bool {
		return !slices.Contains(r.config.RetryTargets, target.UID)
	})
}

// retryUnfinished returns the error whose retry addresses only what this
// attempt could not do: the given target rows, and the steps of the next cycle
// still to queue. It returns nil when nothing is left. Once the next cycle is
// queued the retry is no longer the last step, so it is queued once.
func (r *EscalationStepJobRun) retryUnfinished(targetUIDs []string, unqueued *EscalationNextCycle) error {
	var cause error

	switch {
	case len(targetUIDs) > 0:
		cause = errTargetLookupsFailed
	case unqueued != nil:
		cause = errNextCycleNotQueued
	default:
		return nil
	}

	next := r.config
	next.IsLastStep = unqueued != nil
	next.NextCycle = unqueued
	next.RetryTargets = targetUIDs
	next.SentContacts = slices.Sorted(maps.Keys(r.sentPhones))

	patch, err := json.Marshal(&next)
	if err != nil {
		return fmt.Errorf("marshal escalation step config: %w", err)
	}

	return &jobdef.RetryableError{Err: cause, Config: patch}
}

// isLastAttempt tells whether the worker would refuse to retry this run.
func isLastAttempt(jctx *jobdef.JobContext) bool {
	return jctx.Job != nil && jctx.Job.RetryCount >= jobsvc.RetryPolicyForJob(jctx.Job).MaxRetries
}

// incidentNeedsPaging is the belt-and-braces guard: even if the cancel
// sweep missed this row, we still skip if the incident has been handled.
func incidentNeedsPaging(incident *models.Incident, now time.Time) bool {
	if incident.AcknowledgedAt != nil || incident.ResolvedAt != nil {
		return false
	}
	if incident.SnoozedUntil != nil && incident.SnoozedUntil.After(now) {
		return false
	}
	// Rolled-up child: its cause is somebody else's incident and that incident
	// is the one being paged for. Checked HERE, at fire time, and not only when
	// the cycle was scheduled, because the attachment routinely happens after
	// the steps are queued — a hard parent's own probe usually confirms after
	// its dependents' do (specs 2026-05-03-57 and 2026-08-24-15). Without this
	// gate, retroactive suppression cannot stop a storm already in flight.
	if incident.PagingSuppressed {
		return false
	}

	return true
}

// fanOutStats reports how many targets actually produced an outbound
// page, broken down by mechanism. Used in the escalation event payload.
type fanOutStats struct {
	NotificationJobs int
	DirectEmails     int
	Skipped          int
	// Paged lists the targets that were actually paged (skipped ones are
	// excluded), with names captured at fire time.
	Paged []models.JSONMap
	// LookupFailed lists the target rows that could not be read, neither paged
	// nor skipped: the retry of the step takes them.
	LookupFailed []string
	// Waiting counts the schedules with nobody on call because of their hours:
	// their page waits for the next opening (holdTarget).
	Waiting int
}

// fanOut dispatches each target. `connection` targets enqueue a
// notification job (re-using existing per-channel formatting). `user`,
// `all_admins`, and `schedule` resolve to user emails and send directly
// via the email service. V1 reality: cleanly addressable per-user
// channels are limited to email + Pushover/Ntfy device subscriptions
// (which we do not surface yet); Slack/Discord per-user DMs require a
// per-org bot which is its own spec. Targeting Slack channels remains
// available via the `connection` target type.
// Which targets reach which member (user, all_admins for admins, schedule
// membership) is mirrored by escalationcoverage.targetMatcher; keep them in sync.
//
// fanOutWithSeverity is the severity-aware fan-out. A non-nil filter
// means "only deliver via channel-types in this set"; nil means
// "deliver via the target's own channel as before". Skipped deliveries
// log a warning so operators can reconcile when a severity rules out a
// target's only channel.
func (r *EscalationStepJobRun) fanOutWithSeverity(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, targets []*models.EscalationPolicyTarget,
	filter map[string]bool,
) fanOutStats {
	stats := fanOutStats{}

	for _, target := range targets {
		// First, so that nothing below reads or names a target from elsewhere.
		resolved, err := resolveTarget(ctx, jctx, incident.OrganizationUID, target)

		switch {
		case err == nil:
			r.pageTarget(ctx, jctx, log, incident, target, resolved, filter, &stats)
		case r.config.Hold != nil && errors.Is(err, escalationtarget.ErrNotInOrganization):
			r.recordHeldScheduleGone(ctx, jctx, log, incident)
			stats.Skipped++
		case isTargetRefusal(err):
			r.skipTarget(ctx, jctx, log, incident, target, err)
			stats.Skipped++
		default:
			r.handleFailedLookup(ctx, jctx, log, incident, target, filter, err, &stats)
		}
	}

	return stats
}

// handleFailedLookup deals with a target that could not be read, which says
// nothing about whether it is valid.
//
// A channel gets its notification job anyway: that job reads the incident in
// the channel's organization, so it can only deliver to one of ours, and it
// retries on its own. Under a severity the channel's type decides whether it
// may be paged at all, so there it waits for the retry of the step like a user
// or a schedule, which are never paged unconfirmed. Once the retries are spent
// the target is recorded as skipped.
func (r *EscalationStepJobRun) handleFailedLookup(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, target *models.EscalationPolicyTarget,
	filter map[string]bool, cause error, stats *fanOutStats,
) {
	if target.TargetType == models.EscalationTargetConnection && filter == nil {
		if r.enqueueNotificationFor(ctx, jctx, log, incident, *target.TargetUID, nil) {
			stats.NotificationJobs++
			// Unconfirmed, so unnamed.
			stats.Paged = append(stats.Paged, models.JSONMap{keyTargetType: "integration", keyTargetUID: *target.TargetUID})

			return
		}
	} else if !isLastAttempt(jctx) {
		log.WarnContext(ctx, "escalation target lookup failed, will retry",
			"targetType", string(target.TargetType), "targetUID", target.TargetUID, "error", cause)
		stats.LookupFailed = append(stats.LookupFailed, target.UID)

		return
	}

	r.skipTarget(ctx, jctx, log, incident, target, cause)
	stats.Skipped++
}

// pageTarget pages one confirmed target, unless the severity excludes it.
func (r *EscalationStepJobRun) pageTarget(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, target *models.EscalationPolicyTarget, resolved *resolvedTarget,
	filter map[string]bool, stats *fanOutStats,
) {
	if target.TargetType == models.EscalationTargetConnection {
		if r.connectionPassesSeverityFilter(ctx, log, resolved.Channel, filter) &&
			r.enqueueNotificationFor(ctx, jctx, log, incident, resolved.Channel.UID, resolved.Channel) {
			stats.NotificationJobs++
			stats.Paged = append(stats.Paged, integrationEntry(resolved.Channel))
		} else {
			stats.Skipped++
		}

		return
	}

	if !severityAllowsPersonTargets(filter) {
		log.InfoContext(ctx, "severity skipped person target: no person channel in set",
			"targetType", string(target.TargetType), "targetUID", target.TargetUID)
		stats.Skipped++

		return
	}

	switch target.TargetType {
	case models.EscalationTargetUser:
		stats.DirectEmails += r.pageUser(ctx, jctx, log, incident, resolved.User, filter)
		stats.Paged = append(stats.Paged, userEntry(resolved.User))
	case models.EscalationTargetSchedule:
		if outside := new(oncall.OutsideHoursError); errors.As(resolved.onCallErr, &outside) {
			r.holdOrRetry(ctx, jctx, log, incident, target, resolved.Schedule, filter, outside.NextActiveAt, stats)

			return
		}

		if resolved.onCall == nil {
			r.recordNobodyOnCall(ctx, jctx, log, incident, resolved)
		} else {
			stats.DirectEmails += r.pageSchedule(ctx, jctx, log, incident, resolved.onCall, filter)
		}

		stats.Paged = append(stats.Paged, scheduleEntry(resolved.Schedule, resolved.onCall))
	case models.EscalationTargetAllAdmins:
		stats.DirectEmails += r.pageAllAdmins(ctx, jctx, log, incident, resolved.members, filter)
		stats.Paged = append(stats.Paged, models.JSONMap{keyTargetType: "all_admins"})
	case models.EscalationTargetConnection:
		// Paged above.
	}
}

// Reasons a target is skipped before anything is sent, stored as the skip
// reason of the audit row and the reason of the escalation_failed event.
const (
	skipReasonTargetNotInOrg     = "target_not_in_organization"
	skipReasonOnCallUserNotInOrg = "on_call_user_not_in_organization"
	skipReasonTargetServiceAcct  = "target_is_service_account"
	skipReasonTargetLookupFailed = "target_lookup_failed"
)

// errOnCallUserNotInOrg is returned when a schedule of the organization puts
// on call somebody the organization may not page (a member who left since).
var errOnCallUserNotInOrg = errors.New("the person on call is not a member of this organization")

// resolvedTarget is a target confirmed to be the organization's, with
// everything needed to page and name it: a later lookup could fail, or answer
// differently.
type resolvedTarget struct {
	escalationtarget.Target

	// onCall is the member a schedule puts on call, nil when it puts nobody;
	// onCallErr then says why.
	onCall    *models.User
	onCallErr error
	// members are the organization's, for all_admins.
	members []*models.OrganizationMember
}

// resolveTarget applies the rule of the policy API again when the step fires:
// it covers the policies stored before the rule and a member who left since.
// The person a schedule resolves to must pass it too. An error that is not a
// refusal (isTargetRefusal) is a failed lookup.
func resolveTarget(
	ctx context.Context, jctx *jobdef.JobContext, orgUID string, target *models.EscalationPolicyTarget,
) (*resolvedTarget, error) {
	uid := ""
	if target.TargetUID != nil {
		uid = *target.TargetUID
	}

	found, err := escalationtarget.Resolve(ctx, jctx.DBService, orgUID, target.TargetType, uid)
	if err != nil {
		return nil, err
	}

	resolved := &resolvedTarget{Target: found}

	switch target.TargetType {
	case models.EscalationTargetSchedule:
		resolved.onCall, err = resolveOnCallMember(ctx, jctx, orgUID, uid, mentionResolveTime(jctx))
		if err != nil && !isTargetRefusal(err) && !jobdef.IsRetryable(err) {
			resolved.onCallErr, err = err, nil
		}
	case models.EscalationTargetAllAdmins:
		resolved.members, err = jctx.DBService.ListMembersByOrg(ctx, orgUID)
	case models.EscalationTargetUser, models.EscalationTargetConnection:
	}

	if err != nil {
		return nil, err
	}

	return resolved, nil
}

// isTargetRefusal tells a target the organization may not page from one that
// could not be read.
func isTargetRefusal(err error) bool {
	return errors.Is(err, escalationtarget.ErrNotInOrganization) ||
		errors.Is(err, escalationtarget.ErrServiceAccount) ||
		errors.Is(err, errOnCallUserNotInOrg)
}

// skipTarget records a target refused or never read: an escalation_failed
// event and a skipped audit row, neither naming the target.
func (r *EscalationStepJobRun) skipTarget(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, target *models.EscalationPolicyTarget, cause error,
) {
	reason, detail := skipReasonTargetLookupFailed, "the target could not be read"

	switch {
	case errors.Is(cause, escalationtarget.ErrNotInOrganization):
		reason, detail = skipReasonTargetNotInOrg, escalationtarget.ErrNotInOrganization.Error()
	case errors.Is(cause, errOnCallUserNotInOrg):
		reason, detail = skipReasonOnCallUserNotInOrg, errOnCallUserNotInOrg.Error()
	case errors.Is(cause, escalationtarget.ErrServiceAccount):
		reason, detail = skipReasonTargetServiceAcct, escalationtarget.ErrServiceAccount.Error()
	}

	log.WarnContext(ctx, "escalation target skipped",
		"targetType", string(target.TargetType), "targetUID", target.TargetUID, "reason", reason, "error", cause)
	r.emitEscalationFailed(ctx, jctx, incident, reason, detail)

	source := models.IncidentNotificationSourceEscalationUser

	switch target.TargetType {
	case models.EscalationTargetSchedule:
		source = models.IncidentNotificationSourceEscalationSchedule
	case models.EscalationTargetConnection:
		source = models.IncidentNotificationSourceEscalationConnection
	case models.EscalationTargetAllAdmins:
		source = models.IncidentNotificationSourceEscalationAllAdmins
	case models.EscalationTargetUser:
	}

	r.auditSkip(ctx, jctx, log, incident, source, reason)
}

// maxEscalatedTargets caps the targets listed in an incident.escalated payload.
const (
	maxEscalatedTargets = 20
	keyTargetType       = "type"
	keyTargetUID        = "uid"
	keyTargetName       = "name"
)

func integrationEntry(channel *models.Integration) models.JSONMap {
	return models.JSONMap{keyTargetType: "integration", keyTargetUID: channel.UID, keyTargetName: channel.Name}
}

func userEntry(user *models.User) models.JSONMap {
	return models.JSONMap{keyTargetType: "user", keyTargetUID: user.UID, keyTargetName: user.Name}
}

func scheduleEntry(schedule *models.OnCallSchedule, onCall *models.User) models.JSONMap {
	tgt := models.JSONMap{keyTargetType: "schedule", keyTargetUID: schedule.UID, keyTargetName: schedule.Name}
	if onCall != nil {
		tgt["on_call_user_uid"] = onCall.UID
		tgt["on_call_user_name"] = onCall.Name
	}

	return tgt
}

// resolveSeverityChannels returns the channel-set the step's severity
// allows, or nil when the step has no severity (= no filter, default
// behavior). The returned map keys are channel-type strings ("email",
// "slack", "sms", …).
func (r *EscalationStepJobRun) resolveSeverityChannels(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	severityUID *string, orgUID string,
) map[string]bool {
	if severityUID == nil || *severityUID == "" {
		return nil
	}
	sev, err := jctx.DBService.GetSeverity(ctx, orgUID, *severityUID)
	if err != nil {
		log.WarnContext(ctx, "severity lookup failed; firing without filter",
			"severityUID", *severityUID, "error", err)

		return nil
	}
	out := make(map[string]bool, 8)
	for _, c := range sev.ChannelList() {
		out[c] = true
	}

	return out
}

// connectionPassesSeverityFilter checks whether a connection target's
// underlying channel type is permitted by the severity. Returns true
// when the filter is nil (no severity in play) or when the connection's
// type is in the allowed set. A twilio connection has no severity token of
// its own, so it passes when the severity requests SMS or voice.
func (r *EscalationStepJobRun) connectionPassesSeverityFilter(
	ctx context.Context, log *slog.Logger, conn *models.Integration, filter map[string]bool,
) bool {
	if filter == nil {
		return true
	}

	// A phone connection's type string ("twilio") is not a severity token; it
	// delivers SMS and/or voice, so it passes when either of those is
	// requested. Asked as a CAPABILITY rather than a type comparison, so a
	// second phone integration type would need no change here.
	if caps := models.CapabilitiesFor(conn.Type); caps.CanSendSMS || caps.CanPlaceCall {
		if (caps.CanSendSMS && filter[channelTokenSMS]) || (caps.CanPlaceCall && filter[channelTokenVoice]) {
			return true
		}

		log.InfoContext(ctx, "severity skipped phone connection — neither sms nor voice in set",
			"connectionUID", conn.UID, "channelType", string(conn.Type))

		return false
	}

	if !filter[string(conn.Type)] {
		log.InfoContext(ctx, "severity skipped connection target — channel type not in set",
			"connectionUID", conn.UID, "channelType", string(conn.Type))

		return false
	}

	return true
}

// Severity channel tokens (the strings stored in a severity's channels[]).
const (
	channelTokenEmail        = "email"
	channelTokenSMS          = "sms"
	channelTokenVoice        = "voice"
	channelTokenPush         = "push"
	channelTokenCriticalPush = "critical_push"
	channelTokenWhatsApp     = "whatsapp"
	channelTokenTelegram     = "telegram"
	channelTokenDiscord      = "discord"
)

// severityAllowsPersonTargets reports whether a severity permits paging
// person-type targets (user / schedule / all_admins) at all. A nil filter (no
// severity) allows everything; otherwise any person-deliverable token opens the
// gate, and per-route filtering below narrows to specific contact types.
func severityAllowsPersonTargets(filter map[string]bool) bool {
	return escalationcoverage.SeverityAllowsPersonTargets(filter)
}

// severityAllowsEmail reports whether an email (or Slack DM, which historically
// rides the email token) delivery is permitted.
func severityAllowsEmail(filter map[string]bool) bool {
	return filter == nil || filter[channelTokenEmail]
}

// severityAllowsWebPush reports whether a web-push delivery is permitted:
// nil (everything), the historical email-compat token, or an explicit push token.
func severityAllowsWebPush(filter map[string]bool) bool {
	return filter == nil || filter[channelTokenEmail] ||
		filter[channelTokenPush] || filter[channelTokenCriticalPush]
}

// severityAllowsSMS reports whether an SMS to a phone contact is permitted:
// nil (everything) or an explicit sms token.
func severityAllowsSMS(filter map[string]bool) bool {
	return filter == nil || filter[channelTokenSMS]
}

// severityAllowsVoice reports whether a voice call is permitted. Voice is only
// ever placed on an explicit "voice" token — never on a nil filter — so a
// severity-less escalation never surprises an on-call engineer with a phone
// call.
func severityAllowsVoice(filter map[string]bool) bool {
	return filter[channelTokenVoice]
}

// severityAllowsWhatsApp reports whether a WhatsApp message is permitted. Like
// voice, WhatsApp is only ever sent on an explicit token — never on a nil
// filter — so a severity-less escalation cannot surprise a user with a message
// on a channel they only opted into for specific severities.
func severityAllowsWhatsApp(filter map[string]bool) bool {
	return filter[channelTokenWhatsApp]
}

// severityAllowsTelegram reports whether a Telegram message is permitted:
// a nil filter (no severity attached, so everything the user configured fires)
// or an explicit "telegram" token.
//
// Deliberately NOT the voice/WhatsApp rule. Those two are explicit-token-only
// because each delivery costs money and interrupts hard — a surprise phone call
// is a different kind of event from a chat message. Telegram is free and
// arrives in the same place the user already reads alerts, so it follows the
// email/SMS rule instead: connecting a chat IS the opt-in, and a severity-less
// escalation should reach every channel the user connected. (Spec
// 2026-08-10-04, "Escalation dispatch": *explicit token or nil filter*.)
func severityAllowsTelegram(filter map[string]bool) bool {
	return filter == nil || filter[channelTokenTelegram]
}

// severityAllowsDiscord reports whether a Discord DM delivery is permitted.
//
// Same rule as Telegram, and for the same reason: a Discord DM is free and lands
// where the member already reads alerts, so it follows the email/SMS
// "on unless excluded" rule rather than the voice/WhatsApp "off unless named"
// one. Those two are opt-in only because each delivery costs money and
// interrupts hard.
func severityAllowsDiscord(filter map[string]bool) bool {
	return filter == nil || filter[channelTokenDiscord]
}

// enqueueNotificationFor queues a notification job for the
// incident.escalated event on this connection. conn is nil when it could not
// be read. Returns true on success.
func (r *EscalationStepJobRun) enqueueNotificationFor(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, connectionUID string, conn *models.Integration,
) bool {
	stepUID := r.config.StepUID
	repeatIndex := r.config.RepeatIndex

	return queueNotificationWithAudit(ctx, jctx, log, incident, &NotificationJobConfig{
		ConnectionUID: connectionUID,
		IncidentUID:   incident.UID,
		EventType:     string(models.EventTypeIncidentEscalated),
		// The step that is paging right now — so the channel message names the
		// humans THIS step pages, not whoever step 1 happens to name.
		StepUID:     stepUID,
		RepeatIndex: repeatIndex,
	}, conn, models.IncidentNotificationSourceEscalationConnection, &stepUID, &repeatIndex)
}

// pageUser fans out over a user's notification routes. Falls back to a direct
// email when no routes exist in the DB (preserves V1 behavior for users who
// have not visited Account → Notifications yet).
func (r *EscalationStepJobRun) pageUser(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, user *models.User, filter map[string]bool,
) int {
	routes, err := jctx.DBService.ListUserContactsWithRoutes(ctx, user.UID, incident.OrganizationUID)
	if err != nil || len(routes) == 0 {
		// Fallback: no routes in DB yet — email directly as V1 did, but only
		// when the severity permits email (a sms/voice-only severity must not
		// silently fall back to email).
		if !severityAllowsEmail(filter) {
			return 0
		}

		return r.sendEscalationEmail(
			ctx, jctx, log, incident, user.Email, user.UID,
			models.IncidentNotificationSourceEscalationUser, recipient.ForUser(user),
		)
	}

	sent := 0
	for _, route := range routes {
		if !route.Enabled {
			continue
		}

		sent += r.dispatchRoute(ctx, jctx, log, incident, route, filter)
	}

	return sent
}

// dispatchRoute dispatches a single notification route, honoring the severity
// channel filter per contact type (nil filter = deliver via every route).
func (r *EscalationStepJobRun) dispatchRoute(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, route *models.UserNotificationRoute, filter map[string]bool,
) int {
	if route.Contact == nil {
		log.WarnContext(ctx, "dispatchRoute: route has no contact loaded",
			"routeUID", route.UID)

		return 0
	}

	switch route.Contact.Type {
	case models.UserContactTypeEmail:
		if !severityAllowsEmail(filter) {
			return 0
		}

		// An email contact for an address other than the member's sign-in
		// email is paged only once its code is confirmed (spec 2026-11-19-02),
		// like an unverified phone or WhatsApp number.
		if route.Contact.VerifiedAt == nil {
			log.InfoContext(ctx, "email contact not verified; skipping route",
				"contactUID", route.Contact.UID)

			return 0
		}

		return r.sendEscalationEmail(
			ctx, jctx, log, incident,
			route.Contact.Value, route.UserUID,
			models.IncidentNotificationSourceEscalationUser, emailContactLocale(ctx, jctx, route),
		)
	case models.UserContactTypeSlackUser:
		return r.sendEscalationSlackDM(ctx, jctx, log, incident, route, filter)
	case models.UserContactTypeWebPush:
		if !severityAllowsWebPush(filter) {
			return 0
		}

		return r.sendWebPush(ctx, jctx, log, incident, route)
	case models.UserContactTypePhone:
		return r.pagePhone(ctx, jctx, log, incident, route, filter)
	case models.UserContactTypeWhatsApp:
		return r.pageWhatsApp(ctx, jctx, log, incident, route, filter)
	case models.UserContactTypeTelegram:
		return r.pageTelegram(ctx, jctx, log, incident, route, filter)
	case models.UserContactTypeDiscord:
		return r.pageDiscord(ctx, jctx, log, incident, route, filter)
	default:
		log.WarnContext(ctx, "unknown contact type; skipping route",
			"type", route.Contact.Type,
			"contactUID", route.Contact.UID)

		return 0
	}
}

// sendEscalationSlackDM delivers an escalation DM to a per-user slack_user
// contact through the org's Slack connection. Extracted from dispatchRoute so
// that switch stays a routing table rather than an implementation.
func (r *EscalationStepJobRun) sendEscalationSlackDM(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, route *models.UserNotificationRoute, filter map[string]bool,
) int {
	if !severityAllowsEmail(filter) {
		// Slack DMs historically ride the email token.
		return 0
	}

	slackConn, connErr := jctx.DBService.GetSlackChannelForOrg(ctx, incident.OrganizationUID)
	if connErr != nil {
		log.WarnContext(ctx, "slack channel not found for org; skipping route",
			"orgUID", incident.OrganizationUID,
			"contactUID", route.Contact.UID,
			"error", connErr)

		return 0
	}

	// The bot token lives in the connection's encrypted settings_private
	// envelope, so it can only be read through the shared helper. A failed
	// decrypt is an operator problem (no master key on this process) and is
	// logged as such — distinct from a connection that genuinely never
	// completed its install. Both still skip the route rather than fail the
	// escalation step.
	accessToken, tokenErr := slackclient.BotToken(ctx, jctx.Services.Credentials, slackConn)
	if tokenErr != nil {
		if errors.Is(tokenErr, slackclient.ErrSlackNotConnected) {
			log.WarnContext(ctx, "slack access token not configured; skipping route",
				"orgUID", incident.OrganizationUID, "contactUID", route.Contact.UID)
		} else {
			log.ErrorContext(ctx, "failed to decrypt slack connection settings; skipping route",
				"orgUID", incident.OrganizationUID, "contactUID", route.Contact.UID,
				"connectionUID", slackConn.UID, "error", tokenErr)
		}

		return 0
	}

	checkName := escalationUnknownCheckName
	if check, checkErr := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID); checkErr == nil {
		checkName = escalationCheckName(check)
	}

	baseURL := appBaseURL(jctx)
	orgSlug := orgSlugForOrg(ctx, jctx, log, incident.OrganizationUID)
	text := escalationSlackDMMessage(incident, checkName, orgSlug, baseURL)

	r.attempts++

	if err := postSlackDM(ctx, accessToken, route.Contact.Value, text); err != nil {
		r.handleSlackDMFailure(ctx, jctx, log, route, err)

		return 0
	}

	if route.Contact.DeliveryFailedAt != nil {
		if clearErr := jctx.DBService.SetUserContactDeliveryFailure(ctx, route.Contact.UID, nil, ""); clearErr != nil {
			log.WarnContext(ctx, "failed to clear slack contact delivery failure",
				"contactUID", route.Contact.UID, "error", clearErr)
		}
	}

	return 1
}

// handleSlackDMFailure logs a failed Slack DM and, when Slack rejected the
// recipient itself, flags the contact. A contact already flagged is still
// tried (an id can come back) but its repeat failure is logged at DEBUG, so a
// dead contact yields one WARN rather than one per escalation repeat.
func (r *EscalationStepJobRun) handleSlackDMFailure(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	route *models.UserNotificationRoute, err error,
) {
	code, recipient := slackclient.IsRecipientError(err)
	level := slog.LevelWarn

	switch {
	case !recipient:
	case route.Contact.DeliveryFailedAt != nil:
		level = slog.LevelDebug
	default:
		flagSlackContact(ctx, jctx, log, route.Contact, code)
	}

	log.Log(ctx, level, "failed to send escalation Slack DM",
		"contactUID", route.Contact.UID,
		"userUID", route.UserUID,
		"slackError", code,
		"error", err)
}

// flagSlackContact records the delivery failure on the contact. A failed write
// is logged and never fails the escalation step.
func flagSlackContact(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger, contact *models.UserContact, code string,
) {
	now := time.Now()

	if err := jctx.DBService.SetUserContactDeliveryFailure(ctx, contact.UID, &now, code); err != nil {
		log.WarnContext(ctx, "failed to flag unreachable slack contact",
			"contactUID", contact.UID, "error", err)

		return
	}

	contact.DeliveryFailedAt = &now
	contact.DeliveryFailureCode = &code
}

// escalationSlackDMMessage builds the Slack DM text for a per-user escalation
// notification. The incident is addressed by its short #N reference and check
// name — never the UID, which must never appear in visible text — mirroring
// escalationWebPushMessage. When baseURL and orgSlug resolve to a full
// incident URL, the dashboard mention is hyperlinked with Slack's <url|text>
// syntax; otherwise it degrades to plain text with no link, as the phone/SMS
// path already does.
func escalationSlackDMMessage(incident *models.Incident, checkName, orgSlug, baseURL string) string {
	ref := incidentRefWord
	if incident.Number > 0 {
		ref = fmt.Sprintf("%s #%d", incidentRefWord, incident.Number)
	}

	dashboard := "Open the dashboard"
	if url := escalationIncidentURL(baseURL, orgSlug, incident); url != "" {
		dashboard = fmt.Sprintf("<%s|%s>", url, dashboard)
	}

	return fmt.Sprintf(
		"[escalation] %s for %s requires your attention. %s to acknowledge or resolve.",
		ref, checkName, dashboard,
	)
}

// sendWebPush delivers a Web Push notification for a per-user webpush contact.
// Dead subscriptions (404/410) are pruned by soft-deleting the contact row.
func (r *EscalationStepJobRun) sendWebPush(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, route *models.UserNotificationRoute,
) int {
	if jctx.Services == nil || jctx.Services.WebPushOptions.VAPIDPublicKey == "" {
		log.WarnContext(ctx, "web push not configured; skipping route",
			"contactUID", route.Contact.UID)

		return 0
	}

	checkName := escalationUnknownCheckName
	if check, checkErr := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID); checkErr == nil {
		checkName = escalationCheckName(check)
	}

	orgSlug := orgSlugForOrg(ctx, jctx, log, incident.OrganizationUID)
	msg := escalationWebPushMessage(incident, checkName, orgSlug)

	// value carries only the public hint once keys.auth is sealed; open the
	// envelope to push against the real subscription. A contact that cannot be
	// opened is logged and skipped, same as an undecryptable Slack token: one
	// unreadable row must not fail the step.
	value, openErr := credentials.OpenContactValue(ctx, jctx.Services.Credentials, route.Contact)
	if openErr != nil {
		log.WarnContext(ctx, "failed to open web push contact; skipping route",
			"contactUID", route.Contact.UID, "error", openErr)

		return 0
	}

	r.attempts++

	err := webpush.Send(ctx, jctx.Services.WebPushOptions, value, msg)
	if errors.Is(err, webpush.ErrSubscriptionGone) {
		log.InfoContext(ctx, "web push subscription gone; pruning contact",
			"contactUID", route.Contact.UID)

		if deleteErr := jctx.DBService.DeleteUserContact(ctx, route.Contact.UID); deleteErr != nil {
			log.WarnContext(ctx, "failed to prune gone web push contact",
				"contactUID", route.Contact.UID, "error", deleteErr)
		}

		return 0
	}

	if err != nil {
		log.WarnContext(ctx, "failed to send web push notification",
			"contactUID", route.Contact.UID, "error", err)

		return 0
	}

	stepUID := r.auditStepUID()
	repeatIndex := r.config.RepeatIndex

	n := models.NewIncidentNotificationForUser(
		incident.OrganizationUID, incident.UID, string(models.EventTypeIncidentEscalated),
		models.IncidentNotificationSourceEscalationUser, route.UserUID, "webpush",
		stepUID, &repeatIndex,
	)
	if auditErr := jctx.DBService.CreateIncidentNotification(ctx, n); auditErr != nil {
		log.WarnContext(ctx, "failed to create web push notification audit row", "error", auditErr)
	}

	_ = jctx.DBService.MarkIncidentNotificationSentByUID(ctx, n.UID, time.Now(), "")

	return 1
}

// escalationWebPushMessage builds the push content for a per-user escalation
// notification. The incident is addressed by its short #N reference, never the
// UID, and the URL is the in-app incident page (relative, like the org-channel
// webpush sender — the service worker resolves it against its own origin) so a
// click lands on the incident rather than the generic dashboard.
func escalationWebPushMessage(incident *models.Incident, checkName, orgSlug string) *webpush.Message {
	ref := "Incident"
	if incident.Number > 0 {
		ref = fmt.Sprintf("Incident #%d", incident.Number)
	}

	url := ""
	if orgSlug != "" && incident.UID != "" {
		url = config.DashboardBasePath + "/orgs/" + orgSlug + "/incidents/" + incident.UID
	}

	return &webpush.Message{
		Title: "[ESCALATED] " + checkName,
		Body:  fmt.Sprintf("%s for %s requires your attention.", ref, checkName),
		URL:   url,
		Event: string(models.EventTypeIncidentEscalated),
		// Same rule as the other channels: a degradation does not raise the priority.
		Critical:    incident.Kind != models.IncidentKindDegraded,
		IncidentUID: incident.UID,
		Urgent:      true,
	}
}

// pagePhone delivers to a per-user verified phone contact: an SMS when the
// severity requests it, and/or a voice call when the severity requests voice
// and the connection has a voice_from_number. An unverified number is never
// contacted, and a missing provider degrades to today's info-log skip.
func (r *EscalationStepJobRun) pagePhone(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, route *models.UserNotificationRoute, filter map[string]bool,
) int {
	contact := route.Contact

	if contact.VerifiedAt == nil {
		log.InfoContext(ctx, "phone contact not verified; skipping route",
			"contactUID", contact.UID, "userUID", route.UserUID)

		return 0
	}

	wantSMS := severityAllowsSMS(filter)
	wantVoice := severityAllowsVoice(filter)
	if !wantSMS && !wantVoice {
		return 0
	}

	resolution, wantSMS, wantVoice := resolvePhoneProviders(
		ctx, jctx, log, incident, contact, wantSMS, wantVoice,
	)
	if resolution == nil {
		return 0
	}

	baseURL := appBaseURL(jctx)
	orgSlug := r.orgSlugFor(ctx, jctx, log, incident.OrganizationUID)
	ackToken := r.buildPhoneAckToken(ctx, jctx, incident, contact.Value)

	sent := 0
	// ORDER IS LOAD-BEARING: the instance-spend guards run BEFORE the per-org
	// reservation. reservePhoneChannel consumes the hourly bucket and writes
	// the durable monthly counter, and there is no compensating release — so
	// reserving first and refusing second would charge the org monthly quota
	// for a message that was never sent. Silently, and on a metered plan.
	if wantSMS && r.reserveInstanceSMSSpend(ctx, jctx, log, incident, resolution, contact.Value) &&
		r.reservePhoneChannel(ctx, jctx, log, incident, contact.Value, models.UsageCounterKindSMS,
			!resolution.InstanceCredentialsForSMS()) &&
		r.sendPhoneSMS(ctx, jctx, log, incident, route, resolution, baseURL, orgSlug, ackToken) {
		sent++
	}

	if wantVoice && r.reservePhoneChannel(ctx, jctx, log, incident, contact.Value, models.UsageCounterKindVoice,
		!resolution.InstanceCredentialsForVoice()) &&
		r.placePhoneCall(ctx, jctx, log, incident, route, resolution, baseURL, ackToken) {
		sent++
	}

	return sent
}

// resolvePhoneProviders performs the two-step, per-capability resolution: the
// org's own Twilio integration first (bring-your-own), then the instance-level
// provider. An org with no integration of its own is NOT left resolving to
// nothing — that is the whole point of the server-provided default.
//
// Returns the resolution plus the capabilities that are actually deliverable,
// or a nil resolution when there is nothing to send at all. A missing provider
// degrades to an info-log skip; it never fails the escalation step.
func resolvePhoneProviders(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, contact *models.UserContact, wantSMS, wantVoice bool,
) (*smssvc.Resolution, bool, bool) {
	if jctx.Services == nil || jctx.Services.SMS == nil {
		log.InfoContext(ctx, "sms resolver not wired; skipping phone route",
			"contactUID", contact.UID, "orgUID", incident.OrganizationUID)

		return nil, false, false
	}

	resolution, err := jctx.Services.SMS.Resolve(ctx, incident.OrganizationUID)
	if err != nil {
		log.InfoContext(ctx, "could not resolve a phone provider; skipping phone route",
			"contactUID", contact.UID, "orgUID", incident.OrganizationUID, "error", err)

		return nil, false, false
	}

	if wantSMS && !resolution.SMSAvailable() {
		log.InfoContext(ctx, "sms requested but no provider available; skipping",
			"contactUID", contact.UID, "orgUID", incident.OrganizationUID)

		wantSMS = false
	}

	if wantVoice && !resolution.VoiceAvailable() {
		log.InfoContext(ctx, "voice requested but no caller ID configured; skipping call",
			"contactUID", contact.UID, "orgUID", incident.OrganizationUID)

		wantVoice = false
	}

	if !wantSMS && !wantVoice {
		return nil, false, false
	}

	return resolution, wantSMS, wantVoice
}

// reserveInstanceSMSSpend applies the INSTANCE-SPEND guards — the
// instance-wide hourly cap and the destination-country allow-list — and
// returns true when the send may proceed.
//
// It applies to server-credential sends ONLY. A bring-your-own send bills the
// customer's own account, so it neither consumes the shared cap nor is gated
// by an allow-list chosen for this instance's bill. Nor does it consume the
// plan's monthly SMS/voice cap: reservePhoneChannel applies only the per-org
// hourly runaway guard to it, as the safety belt against a broken loop.
//
// A breach logs loudly and records a skipped audit row: it must never fail
// silently, because what it silently drops is an alert.
func (r *EscalationStepJobRun) reserveInstanceSMSSpend(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, resolution *smssvc.Resolution, phone string,
) bool {
	if !resolution.InstanceCredentialsForSMS() {
		return true
	}

	if jctx.Services == nil || jctx.Services.Entitlements == nil {
		return true
	}

	err := jctx.Services.Entitlements.ReserveInstanceSMS(ctx, incident.OrganizationUID, phone)
	if err == nil {
		return true
	}

	jctx.Services.Entitlements.LogInstanceSMSBreach(ctx, log, incident.OrganizationUID, err)

	r.attempts++

	reason := "sms_instance_runaway"
	if errors.Is(err, entitlements.ErrCountryNotAllowed) {
		reason = "sms_country_not_allowed"
	}

	r.auditPhoneSkip(ctx, jctx, log, incident, reason)

	return false
}

// reservePhoneChannel enforces per-run dedup and the per-org reservation
// before a send. Returns true when the send may proceed. A refusal records a
// skipped audit row but never fails the step.
//
// ownCredentials says the send goes through the org's own (bring-your-own)
// provider account: the org pays, so only the hourly runaway guard applies and
// the plan's monthly cap is neither checked nor consumed. Otherwise (instance
// credentials, and WhatsApp always) it is the runaway guard then the monthly
// cap. The first monthly-cap refusal of a kind in a month emails the org's
// admins.
func (r *EscalationStepJobRun) reservePhoneChannel(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, phone, kind string, ownCredentials bool,
) bool {
	r.attempts++

	key := kind + ":" + phone
	if r.sentPhones[key] {
		// Same number+channel already handled in this job run (e.g. user matched
		// via both `user` and `all_admins`).
		return false
	}

	if jctx.Services != nil && jctx.Services.Entitlements != nil {
		if err := reservePhoneUsage(ctx, jctx.Services.Entitlements, incident.OrganizationUID, kind,
			ownCredentials); err != nil {
			log.InfoContext(ctx, "phone channel quota reached; skipping send",
				"kind", kind, "orgUID", incident.OrganizationUID, "ownCredentials", ownCredentials, "error", err)
			r.auditPhoneSkip(ctx, jctx, log, incident, kind+"_quota_exhausted")

			if entitlements.IsMonthlyCapRefusal(err) {
				notifyMonthlyCapReached(ctx, jctx, log, incident.OrganizationUID, kind, err)
			}

			return false
		}
	}

	if r.sentPhones == nil {
		r.sentPhones = make(map[string]bool)
	}
	r.sentPhones[key] = true

	return true
}

// reservePhoneUsage picks the reservation path for one send.
func reservePhoneUsage(
	ctx context.Context, ent *entitlements.Service, orgUID, kind string, ownCredentials bool,
) error {
	switch kind {
	case models.UsageCounterKindVoice:
		if ownCredentials {
			return ent.ReserveCallOwnCredentials(ctx, orgUID)
		}

		return ent.ReserveCall(ctx, orgUID)
	case models.UsageCounterKindWhatsApp:
		// Instance-only channel (Meta Cloud through the server's WABA): always
		// the plan's cap.
		return ent.ReserveWhatsApp(ctx, orgUID)
	default:
		if ownCredentials {
			return ent.ReserveSMSOwnCredentials(ctx, orgUID)
		}

		return ent.ReserveSMS(ctx, orgUID)
	}
}

// auditPhoneSkip records a skipped incident_notifications row for a quota-denied
// SMS/voice send.
func (r *EscalationStepJobRun) auditPhoneSkip(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, reason string,
) {
	stepUID := r.auditStepUID()
	repeatIndex := r.config.RepeatIndex
	n := models.NewSkippedIncidentNotification(
		incident.OrganizationUID, incident.UID, string(models.EventTypeIncidentEscalated),
		models.IncidentNotificationSourceEscalationUser, reason,
		stepUID, &repeatIndex,
	)
	if auditErr := jctx.DBService.CreateIncidentNotification(ctx, n); auditErr != nil {
		log.WarnContext(ctx, "failed to create quota-skip audit row", "error", auditErr)
	}
}

// orgSlugFor resolves the org slug for building user-facing ack URLs. A
// missing org is logged but not fatal (the SMS just ships without an ack link).
func (r *EscalationStepJobRun) orgSlugFor(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger, orgUID string,
) string {
	return orgSlugForOrg(ctx, jctx, log, orgUID)
}

// orgSlugForOrg is the run-independent form of orgSlugFor, shared with the
// incident-resolution-notice job.
func orgSlugForOrg(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger, orgUID string,
) string {
	org, err := jctx.DBService.GetOrganization(ctx, orgUID)
	if err != nil || org == nil {
		log.WarnContext(ctx, "failed to load org slug for phone ack URL", "orgUid", orgUID, "error", err)

		return ""
	}

	return org.Slug
}

// buildPhoneAckToken signs the shared magic-link ack token (incident + phone
// number) reused by the SMS ack link and the voice TwiML flow.
func (r *EscalationStepJobRun) buildPhoneAckToken(
	ctx context.Context, jctx *jobdef.JobContext, incident *models.Incident, phone string,
) string {
	if jctx.AppConfig == nil {
		return ""
	}

	exp := incident.StartedAt.Add(phoneAckTokenTTL)

	token, err := incidentlinks.SignAckLink(ctx, jctx.AppConfig.Auth.LinkKeySource(), incident.UID, phone, exp)
	if err != nil {
		return ""
	}

	return token
}

// phoneCheckName returns the incident's check name, falling back to the
// incident UID when the check has been deleted.
func (r *EscalationStepJobRun) phoneCheckName(
	ctx context.Context, jctx *jobdef.JobContext, incident *models.Incident,
) string {
	return incidentCheckName(ctx, jctx, incident)
}

// incidentCheckName is the run-independent form of phoneCheckName, shared with
// the incident-resolution-notice job.
func incidentCheckName(
	ctx context.Context, jctx *jobdef.JobContext, incident *models.Incident,
) string {
	check, err := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID)
	if err == nil && check != nil && check.Name != nil && *check.Name != "" {
		return *check.Name
	}

	return incident.UID
}

// twilioStatusCallbackURL builds the delivery-status callback URL for a Twilio
// send. connID is the `cid` the callback must carry — the per-org integration
// UID for a bring-your-own send, or smssvc.InstanceCallbackID for a
// server-credential one — and orgUID is echoed as `oid`, exactly like the TwiML
// URL built next to it. Both parameters sit inside the URL Twilio signs, so a
// forged `oid` cannot pass the callback handler's signature check.
//
// Returns "" when there is no reachable base URL (nothing could call us back)
// or no cid to name the credentials the callback must be validated against.
func twilioStatusCallbackURL(baseURL, orgUID, connID string) string {
	if baseURL == "" || connID == "" {
		return ""
	}

	return fmt.Sprintf("%s/api/v1/integrations/twilio/status?cid=%s&oid=%s",
		strings.TrimRight(baseURL, "/"),
		url.QueryEscape(connID), url.QueryEscape(orgUID))
}

// smsStatusCallbackURL returns the delivery-status callback URL for one
// escalation SMS, or "" when this send can produce no Twilio status callback.
//
// A bring-your-own send is signed with the org connection's own auth token, so
// the callback carries that connection's UID. A server-credential send carries
// the instance sentinel — but ONLY when the instance SMS provider is Twilio:
// OVH's API has no per-job callback field (it ignores StatusCallback by design,
// see sms.ovhSender.SendSMS) and its receipts arrive on the service-level DLR
// endpoint with its own token, so asking for a Twilio callback there would be
// requesting a receipt nothing can ever deliver or validate. The same holds
// for SMS Factor, instance or bring-your-own.
func smsStatusCallbackURL(
	cfg *config.Config, baseURL, orgUID string, resolution *smssvc.Resolution,
) string {
	if resolution.SMSMode == smssvc.ModeBringYourOwn {
		// A bring-your-own SMS Factor send has no Conn: its provider takes
		// no Twilio callback, and the instance sentinel would be wrong too.
		if resolution.Conn == nil {
			return ""
		}

		return twilioStatusCallbackURL(baseURL, orgUID, resolution.Conn.UID)
	}

	if cfg == nil || cfg.SMS.ResolvedProvider() != config.SMSProviderTwilio {
		return ""
	}

	return twilioStatusCallbackURL(baseURL, orgUID, smssvc.InstanceCallbackID)
}

// voiceStatusCallbackURL returns the delivery-status callback URL for one
// escalation call. It reuses voiceCallbackConnID so the status URL and the
// TwiML URL of the same call can never disagree on `cid` — an org whose Twilio
// integration configures no voice_from_number places its calls on the
// INSTANCE's credentials, so both URLs must carry the sentinel rather than the
// connection UID. Voice is Twilio-only by construction, so there is no
// provider check to make here.
func voiceStatusCallbackURL(baseURL, orgUID string, resolution *smssvc.Resolution) string {
	return twilioStatusCallbackURL(baseURL, orgUID, voiceCallbackConnID(resolution))
}

// sendPhoneSMS sends one escalation SMS to the contact's number. Returns true
// on success.
func (r *EscalationStepJobRun) sendPhoneSMS(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, route *models.UserNotificationRoute,
	resolution *smssvc.Resolution, baseURL, orgSlug, ackToken string,
) bool {
	name := r.phoneCheckName(ctx, jctx, incident)
	body := fmt.Sprintf("[SolidPing] %s: %s needs attention (escalated).", orgSlug, name)
	if baseURL != "" && orgSlug != "" && ackToken != "" {
		body += fmt.Sprintf(" Ack: %s/api/v1/orgs/%s/incidents/%s/ack?token=%s",
			strings.TrimRight(baseURL, "/"), orgSlug, incident.UID, ackToken)
	}

	body += twilio.OptOutFooter

	res, err := resolution.Sender.SendSMS(ctx, &smssvc.SendParams{
		To:             route.Contact.Value,
		Body:           body,
		StatusCallback: smsStatusCallbackURL(jctx.AppConfig, baseURL, incident.OrganizationUID, resolution),
	})
	if err != nil {
		log.WarnContext(ctx, "failed to send escalation SMS",
			"contactUID", route.Contact.UID, "mode", string(resolution.SMSMode), "error", err)

		return false
	}

	r.auditPhoneSend(ctx, jctx, log, incident, route.UserUID, "sms", providerMessageID(res))

	return true
}

// placePhoneCall places one outbound voice call that fetches the ack TwiML.
// Returns true on success.
func (r *EscalationStepJobRun) placePhoneCall(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, route *models.UserNotificationRoute,
	resolution *smssvc.Resolution, baseURL, ackToken string,
) bool {
	if baseURL == "" {
		log.WarnContext(ctx, "no app base URL configured; cannot place voice call",
			"contactUID", route.Contact.UID)

		return false
	}

	twimlURL := fmt.Sprintf("%s/api/v1/integrations/twilio/voice?cid=%s&oid=%s&iid=%s&token=%s",
		strings.TrimRight(baseURL, "/"),
		url.QueryEscape(voiceCallbackConnID(resolution)),
		url.QueryEscape(incident.OrganizationUID),
		url.QueryEscape(incident.UID), url.QueryEscape(ackToken))

	res, err := resolution.Voice.PlaceCall(ctx, &smssvc.CallParams{
		To:             route.Contact.Value,
		TwiMLURL:       twimlURL,
		StatusCallback: voiceStatusCallbackURL(baseURL, incident.OrganizationUID, resolution),
	})
	if err != nil {
		log.WarnContext(ctx, "failed to place escalation voice call",
			"contactUID", route.Contact.UID, "mode", string(resolution.VoiceMode), "error", err)

		return false
	}

	r.auditPhoneSend(ctx, jctx, log, incident, route.UserUID, "voice", providerMessageID(res))

	return true
}

// voiceCallbackConnID returns the `cid` the TwiML callback should carry: the
// org integration's UID for a bring-your-own call, or the instance sentinel
// for a server-credential one. The callback middleware uses it to pick which
// auth token validates Twilio's signature.
func voiceCallbackConnID(resolution *smssvc.Resolution) string {
	if resolution.VoiceMode == smssvc.ModeBringYourOwn && resolution.Conn != nil {
		return resolution.Conn.UID
	}

	return smssvc.InstanceCallbackID
}

// auditPhoneSend records a sent incident_notifications row for an SMS/voice
// escalation delivery.
func (r *EscalationStepJobRun) auditPhoneSend(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, userUID, channel, messageID string,
) {
	stepUID := r.auditStepUID()
	repeatIndex := r.config.RepeatIndex

	n := models.NewIncidentNotificationForUser(
		incident.OrganizationUID, incident.UID, string(models.EventTypeIncidentEscalated),
		models.IncidentNotificationSourceEscalationUser, userUID, channel,
		stepUID, &repeatIndex,
	)
	if auditErr := jctx.DBService.CreateIncidentNotification(ctx, n); auditErr != nil {
		log.WarnContext(ctx, "failed to create phone notification audit row", "error", auditErr)

		return
	}

	_ = jctx.DBService.MarkIncidentNotificationSentByUID(ctx, n.UID, time.Now(), messageID)
}

// providerMessageID safely extracts the provider's message identifier (a
// Twilio SID, an OVH job id) from a send result.
func providerMessageID(res *smssvc.SendResult) string {
	if res == nil {
		return ""
	}

	return res.ProviderMessageID
}

// postSlackDM sends a DM to slackUserID using the org's Slack bot token.
// The integrations/slack package has no internal dependencies so importing it
// here is safe (no import cycle).
func postSlackDM(ctx context.Context, accessToken, slackUserID, text string) error {
	if accessToken == "" {
		return errEmptySlackToken
	}

	client := slackclient.NewClientWithBaseURL(accessToken, slackDMBaseURL)

	msg := &slackclient.MessageResponse{Text: text}

	_, err := client.PostMessage(ctx, slackclient.PostMessageOptions{
		Channel: slackUserID,
		Message: msg,
	})

	return err
}

// slackDMBaseURL is the Slack Web API root escalation DMs are posted to.
// A variable rather than a constant purely so a test can point it at an
// httptest stand-in, mirroring slack.Service.newAPIClient. Never reassigned
// outside tests.
//
//nolint:gochecknoglobals // test seam for the Slack API endpoint
var slackDMBaseURL = slackclient.SlackAPIBaseURL

// recordNobodyOnCall records a schedule that resolved to nobody (empty rota,
// not started yet) as a soft failure: the other targets and steps continue.
func (r *EscalationStepJobRun) recordNobodyOnCall(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, resolved *resolvedTarget,
) {
	log.WarnContext(ctx, "on-call schedule resolution failed",
		"scheduleUid", resolved.Schedule.UID, "error", resolved.onCallErr)
	r.emitEscalationFailed(ctx, jctx, incident, reasonScheduleResolveFailed, resolved.onCallErr.Error())
	r.auditSkip(ctx, jctx, log, incident,
		models.IncidentNotificationSourceEscalationSchedule, reasonScheduleResolveFailed)
}

// pageSchedule pages the member a schedule puts on call right now.
func (r *EscalationStepJobRun) pageSchedule(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, user *models.User, filter map[string]bool,
) int {
	// Walk all enabled notification routes for the on-call user so that
	// webpush (and any future contact type) is also paged.
	routes, routesErr := jctx.DBService.ListUserContactsWithRoutes(ctx, user.UID, incident.OrganizationUID)
	if routesErr != nil || len(routes) == 0 {
		// Fallback: no routes — email directly, but only when the severity
		// permits email.
		if !severityAllowsEmail(filter) {
			return 0
		}

		return r.sendEscalationEmail(
			ctx, jctx, log, incident, user.Email, user.UID, models.IncidentNotificationSourceEscalationSchedule,
			recipient.ForUser(user),
		)
	}

	sent := 0
	for _, route := range routes {
		if !route.Enabled {
			continue
		}

		sent += r.dispatchRoute(ctx, jctx, log, incident, route, filter)
	}

	if sent == 0 && severityAllowsEmail(filter) {
		// All routes were disabled/unknown/filtered out — fall back to direct
		// email, but only when the severity permits it.
		sent = r.sendEscalationEmail(
			ctx, jctx, log, incident, user.Email, user.UID, models.IncidentNotificationSourceEscalationSchedule,
			recipient.ForUser(user),
		)
	}

	return sent
}

// pageAllAdmins pages the admins among the members of the incident's org.
func (r *EscalationStepJobRun) pageAllAdmins(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, members []*models.OrganizationMember, filter map[string]bool,
) int {
	admins, count, before := 0, 0, r.attempts
	for _, member := range members {
		if !member.Role.AtLeast(models.MemberRoleAdmin) || member.User == nil {
			continue
		}

		admins++
		count += r.pageAdminMember(ctx, jctx, log, incident, member, filter)
	}

	switch {
	case admins == 0:
		r.auditAdminsSkip(ctx, jctx, log, incident, "no_admins")
	case count == 0 && r.attempts == before:
		// Admins exist but none has a channel this step could use. Failed
		// sends already have their own rows.
		r.auditAdminsSkip(ctx, jctx, log, incident, "admins_unreachable")
	}

	return count
}

// auditAdminsSkip records why an all_admins target paged nobody.
func (r *EscalationStepJobRun) auditAdminsSkip(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, reason string,
) {
	r.auditSkip(ctx, jctx, log, incident, models.IncidentNotificationSourceEscalationAllAdmins, reason)
}

// auditSkip records a skipped audit row for a target that paged nobody.
func (r *EscalationStepJobRun) auditSkip(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, source, reason string,
) {
	stepUID := r.auditStepUID()
	repeatIndex := r.config.RepeatIndex
	n := models.NewSkippedIncidentNotification(
		incident.OrganizationUID, incident.UID, string(models.EventTypeIncidentEscalated),
		source, reason,
		stepUID, &repeatIndex,
	)
	if auditErr := jctx.DBService.CreateIncidentNotification(ctx, n); auditErr != nil {
		log.WarnContext(ctx, "failed to create skipped notification audit row", "error", auditErr)
	}
}

// pageAdminMember pages one admin member: walks their enabled routes (severity
// filtered) and falls back to a direct email when no route delivered and the
// severity permits email. Returns the number of pages produced.
func (r *EscalationStepJobRun) pageAdminMember(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, member *models.OrganizationMember, filter map[string]bool,
) int {
	routes, routesErr := jctx.DBService.ListUserContactsWithRoutes(ctx, member.UserUID, incident.OrganizationUID)
	if routesErr != nil || len(routes) == 0 {
		return r.adminFallbackEmail(ctx, jctx, log, incident, member, filter)
	}

	sent := 0
	for _, route := range routes {
		if route.Enabled {
			sent += r.dispatchRoute(ctx, jctx, log, incident, route, filter)
		}
	}

	if sent == 0 {
		return r.adminFallbackEmail(ctx, jctx, log, incident, member, filter)
	}

	return sent
}

// adminFallbackEmail sends a direct escalation email to an admin member when
// the severity permits email and the member has an address.
func (r *EscalationStepJobRun) adminFallbackEmail(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, member *models.OrganizationMember, filter map[string]bool,
) int {
	if member.User.Email == "" || !severityAllowsEmail(filter) {
		return 0
	}

	return r.sendEscalationEmail(
		ctx, jctx, log, incident, member.User.Email, member.UserUID,
		models.IncidentNotificationSourceEscalationAllAdmins, recipient.ForUser(member.User),
	)
}

// sendEscalationEmail sends the escalation-policy email directly via the
// email service, rendered through the shared formatter (escalation.html) so
// it gets the same branding/HTML part as every other transactional email and
// addresses the incident by its human-facing #N reference instead of the raw
// UUID. loc is the reader's language and timezone, resolved by the caller
// (which knows whose address this is). A temporary failure queues an
// escalation_email job. Returns 1 when the mail left or is queued, 0 otherwise.
func (r *EscalationStepJobRun) sendEscalationEmail(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, address, userUID, source string, loc i18n.Locale,
) int {
	if jctx.Services == nil || jctx.Services.EmailSender == nil ||
		jctx.Services.EmailFormatter == nil || address == "" {
		return 0
	}

	r.attempts++

	stepUID := r.auditStepUID()
	repeatIndex := r.config.RepeatIndex

	n := models.NewIncidentNotificationForUser(
		incident.OrganizationUID, incident.UID, string(models.EventTypeIncidentEscalated),
		source, userUID, "email", stepUID, &repeatIndex,
	)

	auditErr := jctx.DBService.CreateIncidentNotification(ctx, n)
	if auditErr != nil {
		log.WarnContext(ctx, "failed to create notification audit row", "error", auditErr)
	}

	retryCfg := &EscalationEmailJobConfig{
		OrganizationUID: incident.OrganizationUID,
		IncidentUID:     incident.UID,
		NotificationUID: n.UID,
		Address:         address,
		Locale:          loc.Lang(),
		Timezone:        loc.Timezone(),
	}

	if r.relayRefusing {
		return retryEscalationEmail(ctx, jctx, log, retryCfg, auditErr == nil, errRelayRefusing)
	}

	messageID, err := deliverEscalationEmail(ctx, jctx, incident, address, loc)
	if err == nil {
		_ = jctx.DBService.MarkIncidentNotificationSentByUID(ctx, n.UID, time.Now(), messageID)

		return 1
	}

	if !isTemporaryEmailError(err) {
		log.WarnContext(ctx, "failed to send escalation email",
			"recipient", email.RedactAddress(address), "error", err)
		_ = jctx.DBService.MarkIncidentNotificationFailedByUID(ctx, n.UID, time.Now(), err.Error())

		return 0
	}

	if errors.Is(err, email.ErrSendDeferred) || email.IsRateLimitSendError(err) {
		r.relayRefusing = true
	}

	return retryEscalationEmail(ctx, jctx, log, retryCfg, auditErr == nil, err)
}

// buildEscalationEmailViewModel assembles the escalation.html view-model for
// the reader in loc. Check/org lookups are best-effort (mirrors
// emitEscalationFailed): a check deleted since the incident opened must not
// block the page, it just loses its name/link.
func buildEscalationEmailViewModel(
	ctx context.Context, jctx *jobdef.JobContext, incident *models.Incident, address string, loc i18n.Locale,
) map[string]any {
	baseURL := appBaseURL(jctx)

	orgSlug := ""
	orgName := ""

	var orgLogoURL *string

	if org, err := jctx.DBService.GetOrganization(ctx, incident.OrganizationUID); err == nil && org != nil {
		orgSlug = org.Slug
		orgName = org.Name
		orgLogoURL = org.LogoURL
	}

	view := EscalationEmail{
		// The Slack DM and web push keep escalationUnknownCheckName (English);
		// the mail speaks its reader's language.
		CheckName:      loc.T("alerts.escalation.unknownCheck"),
		IncidentNumber: incident.Number,
		IncidentURL:    escalationIncidentURL(baseURL, orgSlug, incident),
		StartedAt:      incident.StartedAt,
		FailureCount:   incident.FailureCount,
		FailureReason:  heartbeattext.IncidentReason(loc, incident),
		AckExpiresAt:   incident.StartedAt.Add(incidentlinks.AckTokenTTL),
		DashboardURL:   escalationDashboardRootURL(baseURL),
		DocsURL:        escalationDocsURL(),
	}

	check, checkErr := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID)
	if checkErr == nil && check != nil {
		if name := escalationCheckName(check); name != escalationUnknownCheckName {
			view.CheckName = name
		}

		view.CheckURL = escalationCheckURL(baseURL, orgSlug, check)
		view.CheckTarget = check.TargetURL()
	}

	// The person this escalation wakes up is the one who most needs to say
	// "I'm on it" without opening the dashboard first.
	if jctx.AppConfig != nil {
		view.AckURL = incidentlinks.AckLinkURL(ctx, jctx.AppConfig.Auth.LinkKeySource(),
			baseURL, orgSlug, incident.UID, address, view.AckExpiresAt)
	}

	viewModel := view.Data()
	// The org row was loaded for the slug anyway, so branding is free here.
	email.ApplyOrgBranding(viewModel, orgName, orgSlug, orgLogoURL)

	return viewModel
}

// emailContactLocale is the reader of an escalation mail sent to one of a
// user's email contacts: the account behind that address when there is one,
// else the user who owns the contact.
func emailContactLocale(ctx context.Context, jctx *jobdef.JobContext, route *models.UserNotificationRoute) i18n.Locale {
	var owner *models.User
	if user, err := jctx.DBService.GetUser(ctx, route.UserUID); err == nil {
		owner = user
	}

	return recipient.NewResolver(jctx.DBService).
		ForAddress(ctx, "", route.Contact.Value, recipient.HintFromUser(owner))
}

// EscalationEmail is what escalation.html shows. The email preview builds its
// fixture through Data too, so the two cannot drift apart.
type EscalationEmail struct {
	CheckName      string
	CheckURL       string
	CheckTarget    string
	IncidentNumber int64
	IncidentURL    string
	StartedAt      time.Time
	FailureCount   int
	FailureReason  string
	// AckURL is the reader's own "I'm on it" magic link, valid until
	// AckExpiresAt.
	AckURL       string
	AckExpiresAt time.Time
	DashboardURL string
	DocsURL      string
}

// Data is the escalation.html view model. Times stay time.Time: the template
// formats them in the reader's language and zone.
func (e *EscalationEmail) Data() map[string]any {
	return map[string]any{
		viewModelKeyCheckName: e.CheckName,
		"CheckURL":            e.CheckURL,
		"IncidentNumber":      e.IncidentNumber,
		"IncidentURL":         e.IncidentURL,
		"StartedAt":           e.StartedAt,
		"FailureCount":        e.FailureCount,
		"FailureReason":       e.FailureReason,
		"CheckTarget":         e.CheckTarget,
		"AckURL":              e.AckURL,
		"AckExpiresAt":        e.AckExpiresAt,
		"DashboardURL":        e.DashboardURL,
		"DocsURL":             e.DocsURL,
	}
}

// escalationUnknownCheckName is the fallback check name when the check has
// been deleted since the incident opened (or has neither Name nor Slug).
const escalationUnknownCheckName = "Unknown check"

// incidentRefWord is the bare word used when an incident has no number yet.
// Shared by the Slack DM and Discord DM renderers so goconst stays quiet and the
// two channels cannot drift on the wording.
const incidentRefWord = "Incident"

// viewModelKeyCheckName is the escalation.html view-model key for the check
// name — pulled into a constant alongside escalationUnknownCheckName so
// goconst doesn't flag the literal (job_email_test.go uses the same "CheckName"
// string in unrelated template-data fixtures elsewhere in this package).
const viewModelKeyCheckName = "CheckName"

// escalationCheckName returns the check name from Name or Slug, falling back
// to escalationUnknownCheckName — mirrors notifications.getCheckName,
// duplicated locally to avoid an import cycle (notifications already imports
// jobtypes' sibling packages) for one small helper.
func escalationCheckName(check *models.Check) string {
	if check == nil {
		return escalationUnknownCheckName
	}

	if check.Name != nil && *check.Name != "" {
		return *check.Name
	}

	if check.Slug != nil && *check.Slug != "" {
		return *check.Slug
	}

	return escalationUnknownCheckName
}

// escalationCheckURL builds the dashboard URL for a check's detail page.
// Built from the check's UID rather than its slug: the UID never changes, so
// the link keeps working after a check rename, and it never hits the
// nil-slug fallback that would otherwise leave the check unlinked. Returns ""
// when any required component is missing.
func escalationCheckURL(baseURL, orgSlug string, check *models.Check) string {
	if baseURL == "" || orgSlug == "" || check == nil || check.UID == "" {
		return ""
	}

	return fmt.Sprintf("%s%s/orgs/%s/checks/%s",
		strings.TrimRight(baseURL, "/"), config.DashboardBasePath, orgSlug, check.UID)
}

// escalationIncidentURL builds the dashboard URL for an incident's detail
// page. Returns "" when any required component is missing.
func escalationIncidentURL(baseURL, orgSlug string, incident *models.Incident) string {
	if baseURL == "" || orgSlug == "" || incident == nil || incident.UID == "" {
		return ""
	}

	return fmt.Sprintf("%s%s/orgs/%s/incidents/%s",
		strings.TrimRight(baseURL, "/"), config.DashboardBasePath, orgSlug, incident.UID)
}

// escalationDashboardRootURL returns the dash0 root URL for the email footer
// link, or "" when baseURL is empty.
func escalationDashboardRootURL(baseURL string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		return ""
	}

	return baseURL + config.DashboardBasePath
}

// escalationDocsURL returns the documentation site root for the email footer
// link.
func escalationDocsURL() string {
	return config.DocsSiteURL
}

// emitEscalationFailed records a soft failure for the timeline.
func (r *EscalationStepJobRun) emitEscalationFailed(
	ctx context.Context, jctx *jobdef.JobContext, incident *models.Incident, reason, detail string,
) {
	event := models.NewEvent(incident.OrganizationUID, models.EventTypeIncidentEscalationFailed, models.ActorTypeSystem)
	event.IncidentUID = &incident.UID
	event.CheckUID = incident.OptionalCheckUID()
	event.Payload = models.JSONMap{
		"reason":    reason,
		"detail":    detail,
		"check_uid": incident.CheckUID,
	}
	// Best-effort: the check may have been deleted since the incident opened;
	// don't fail the escalation-failure record over a missing slug/name.
	check, chkErr := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID)
	if chkErr == nil && check != nil {
		event.Payload["check_slug"] = check.Slug
		event.Payload["check_name"] = check.Name
	}
	_ = jctx.DBService.CreateEvent(ctx, event)
}

// scheduleNextCycle schedules the next repeat cycle's steps if the
// policy still has repeats remaining, continuing where an earlier attempt
// stopped. On error it also returns how far it got, for the retry.
func (r *EscalationStepJobRun) scheduleNextCycle(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, policy *models.EscalationPolicy,
) (*EscalationNextCycle, error) {
	if policy.RepeatMax == 0 || r.config.RepeatIndex >= policy.RepeatMax {
		return nil, nil //nolint:nilnil // no next cycle, nothing left to queue
	}
	if policy.RepeatAfterSeconds == nil {
		return nil, nil //nolint:nilnil // no next cycle, nothing left to queue
	}

	cycle := r.config.NextCycle
	if cycle == nil {
		scheduleNow := time.Now()
		if jctx.Services != nil && jctx.Services.Clock != nil {
			scheduleNow = jctx.Services.Clock.Now()
		}

		cycle = &EscalationNextCycle{
			StartAt: scheduleNow.Add(time.Duration(*policy.RepeatAfterSeconds) * time.Second),
		}
	}

	steps, err := jctx.DBService.ListEscalationPolicySteps(ctx, policy.UID)
	if err != nil {
		return cycle, err
	}

	if err := queueCycle(
		ctx, jctx.Services.Jobs, incident, policy, steps, cycle, r.config.RepeatIndex+1, log,
	); err != nil {
		return cycle, err
	}

	return nil, nil //nolint:nilnil // fully queued, nothing left to queue
}

// emitEscalatedEvent records what fired for the incident timeline.
func (r *EscalationStepJobRun) emitEscalatedEvent(
	ctx context.Context, jctx *jobdef.JobContext, log *slog.Logger,
	incident *models.Incident, policy *models.EscalationPolicy, step *models.EscalationPolicyStep,
	targetCount int, stats *fanOutStats,
) {
	event := models.NewEvent(incident.OrganizationUID, models.EventTypeIncidentEscalated, models.ActorTypeSystem)
	event.IncidentUID = &incident.UID
	event.CheckUID = incident.OptionalCheckUID()
	event.Payload = models.JSONMap{
		"step_uid":          r.config.StepUID,
		"repeat_index":      r.config.RepeatIndex,
		"target_count":      targetCount,
		"notification_jobs": stats.NotificationJobs,
		"direct_emails":     stats.DirectEmails,
		"skipped":           stats.Skipped,
		"source":            "escalation_policy",
		"policy_uid":        r.config.PolicyUID,
	}

	// A held page outlives its step, or its policy.
	if step != nil {
		event.Payload["step_position"] = step.Position
	}

	if policy != nil {
		event.Payload["policy_uid"] = policy.UID
		event.Payload["policy_name"] = policy.Name
	}

	paged := stats.Paged
	if len(paged) > maxEscalatedTargets {
		paged = paged[:maxEscalatedTargets]
	}
	event.Payload["targets"] = paged

	check, err := jctx.DBService.GetCheck(ctx, incident.OrganizationUID, incident.CheckUID)
	if err == nil && check != nil {
		event.Payload["check_slug"] = check.Slug
		event.Payload["check_name"] = check.Name
	}

	if err := jctx.DBService.CreateEvent(ctx, event); err != nil {
		log.WarnContext(ctx, "failed to record escalated event", "error", err)
	}
}

// ScheduleEscalationCycle schedules every step in `steps` for the given
// repeat cycle. Step 0's delay_seconds is applied to startAt; subsequent
// steps stack their delay_seconds onto the previous fire time.
//
// Exported because the incident-open path also calls it (cycle 0).
func ScheduleEscalationCycle(
	ctx context.Context, jobs jobsvc.Service,
	incident *models.Incident, policy *models.EscalationPolicy,
	steps []*models.EscalationPolicyStep, startAt time.Time, repeatIndex int,
	log *slog.Logger,
) error {
	return queueCycle(ctx, jobs, incident, policy, steps, &EscalationNextCycle{StartAt: startAt}, repeatIndex, log)
}

// queueCycle queues the steps of a cycle that are not queued yet, and adds
// each one to cycle.QueuedSteps. It stops at the first that is refused.
func queueCycle(
	ctx context.Context, jobs jobsvc.Service,
	incident *models.Incident, policy *models.EscalationPolicy,
	steps []*models.EscalationPolicyStep, cycle *EscalationNextCycle, repeatIndex int,
	log *slog.Logger,
) error {
	cumulative := cycle.StartAt

	for i, step := range steps {
		cumulative = cumulative.Add(time.Duration(step.DelaySeconds) * time.Second)
		fireAt := cumulative
		isLast := i == len(steps)-1

		if slices.Contains(cycle.QueuedSteps, step.UID) {
			continue
		}

		cfg, err := json.Marshal(EscalationStepJobConfig{
			IncidentUID: incident.UID,
			StepUID:     step.UID,
			PolicyUID:   policy.UID,
			RepeatIndex: repeatIndex,
			IsLastStep:  isLast,
		})
		if err != nil {
			return fmt.Errorf("marshal escalation step config: %w", err)
		}

		if _, err := jobs.CreateJob(
			ctx, incident.OrganizationUID, string(jobdef.JobTypeEscalationStep), cfg,
			&jobsvc.JobOptions{ScheduledAt: &fireAt},
		); err != nil {
			log.WarnContext(ctx, "failed to schedule escalation step",
				"stepUid", step.UID, "fireAt", fireAt, "error", err)

			return err
		}

		cycle.QueuedSteps = append(cycle.QueuedSteps, step.UID)
	}

	return nil
}

// resolveOnCallUser asks the on-call resolver of the job's own server
// (services.Registry.OnCall), or answers ErrOnCallResolverNotWired when it has
// none.
func resolveOnCallUser(
	ctx context.Context, jctx *jobdef.JobContext, scheduleUID string, when time.Time,
) (*models.User, error) {
	if jctx.Services == nil || jctx.Services.OnCall == nil {
		return nil, ErrOnCallResolverNotWired
	}

	return jctx.Services.OnCall(ctx, scheduleUID, when)
}

// resolveOnCallMember is resolveOnCallUser for a schedule already known to be
// one of orgUID's. It answers errOnCallUserNotInOrg when the person on call is
// not somebody the organization may page, and a RetryableError when that could
// not be read (a resolver answers its own failed lookups the same way).
func resolveOnCallMember(
	ctx context.Context, jctx *jobdef.JobContext, orgUID, scheduleUID string, at time.Time,
) (*models.User, error) {
	user, err := resolveOnCallUser(ctx, jctx, scheduleUID, at)
	if err != nil {
		return nil, err
	}

	err = escalationtarget.Check(ctx, jctx.DBService, orgUID, models.EscalationTargetUser, user.UID)
	if errors.Is(err, escalationtarget.ErrNotInOrganization) || errors.Is(err, escalationtarget.ErrServiceAccount) {
		return nil, errOnCallUserNotInOrg
	}

	if err != nil {
		return nil, jobdef.NewRetryableError(err)
	}

	return user, nil
}
