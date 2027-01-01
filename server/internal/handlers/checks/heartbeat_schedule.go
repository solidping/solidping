package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/cronexpr"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeatschedule"
	"github.com/fclairamb/solidping/server/internal/utils/timeutils"
)

// When a heartbeat is expected (spec 2027-01-01-07). Every door into a check
// (create, update, upsert, import, dry run, validation) resolves these fields
// through resolveHeartbeat.

// Wire names of the heartbeat fields.
const (
	fieldSchedule         = "schedule"
	fieldScheduleCron     = "schedule.cron"
	fieldScheduleTimezone = "schedule.timezone"
	fieldGraceSeconds     = "graceSeconds"
	fieldMaxRunSeconds    = "maxRunSeconds"
)

// CodeInvalidSchedule covers the cron, the timezone, the grace time and the run
// limit of a heartbeat, and what they exclude.
const CodeInvalidSchedule = "INVALID_SCHEDULE"

const (
	// defaultScheduleTimezone is the timezone of a cron that names none.
	defaultScheduleTimezone = "UTC"
	// MaxHeartbeatSeconds bounds a grace time and a run limit: one year.
	MaxHeartbeatSeconds = 366 * 24 * 3600
	// previewOccurrences is how many occurrences the preview returns.
	previewOccurrences = 5
)

// CheckSchedule is the cron a heartbeat follows.
type CheckSchedule struct {
	// Cron is a 5-field expression, or a macro such as @daily.
	Cron string `json:"cron"`
	// Timezone is the IANA timezone of the cron. Empty means UTC.
	Timezone string `json:"timezone,omitempty"`
}

// OptionalSchedule is a schedule a PATCH can set, clear (null) or leave alone.
type OptionalSchedule struct {
	// Set is true when the field was present in the request, null included.
	Set   bool
	Value *CheckSchedule
}

// UnmarshalJSON records that the field was present.
func (o *OptionalSchedule) UnmarshalJSON(data []byte) error {
	o.Set = true
	o.Value = nil

	if err := json.Unmarshal(data, &o.Value); err != nil {
		return fmt.Errorf("%s: %w", fieldSchedule, err)
	}

	return nil
}

// MarshalJSON renders the schedule, or null.
func (o OptionalSchedule) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Value)
}

// IsZero reports an absent field, so `omitzero` drops it on marshal.
func (o OptionalSchedule) IsZero() bool {
	return !o.Set
}

// CheckHeartbeatResponse is the live state of a heartbeat, read-only.
type CheckHeartbeatResponse struct {
	// ExpectedAt is when the next signal is expected.
	ExpectedAt *time.Time `json:"expectedAt,omitempty"`
	// DeadlineAt is when its absence is reported, or when the run in progress
	// has lasted too long. Omitted for a heartbeat without a cron or a grace
	// time and with no run: it is evaluated once per period.
	DeadlineAt *time.Time `json:"deadlineAt,omitempty"`
	// LastBeatAt is the time of the last signal.
	LastBeatAt *time.Time `json:"lastBeatAt,omitempty"`
	// RunStartedAt is set while a run is in progress.
	RunStartedAt *time.Time `json:"runStartedAt,omitempty"`
}

// heartbeatRequest is the part of a write request that says when a heartbeat is
// expected, and what it excludes.
type heartbeatRequest struct {
	schedule     OptionalSchedule
	grace        OptionalInt
	maxRun       OptionalInt
	period       *string
	confirmation *int
	recovery     *int
}

func (r *UpdateCheckRequest) heartbeat() *heartbeatRequest {
	return &heartbeatRequest{
		schedule: r.Schedule, grace: r.GraceSeconds, maxRun: r.MaxRunSeconds, period: r.Period,
		confirmation: r.ConfirmationPeriodSeconds, recovery: r.RecoveryPeriodSeconds,
	}
}

func (r *UpsertCheckRequest) heartbeat() *heartbeatRequest {
	return &heartbeatRequest{
		schedule: r.Schedule, grace: r.GraceSeconds, maxRun: r.MaxRunSeconds, period: r.Period,
		confirmation: r.ConfirmationPeriodSeconds, recovery: r.RecoveryPeriodSeconds,
	}
}

// applyUpsertIncidentTiming copies on a PATCH when a heartbeat is expected, and
// whether its incidents are listed.
func applyUpsertIncidentTiming(update *UpdateCheckRequest, req *UpsertCheckRequest) {
	update.Schedule = req.Schedule
	update.GraceSeconds = req.GraceSeconds
	update.MaxRunSeconds = req.MaxRunSeconds
	update.QuietIncidents = req.QuietIncidents
}

// createHeartbeatRequest is a heartbeatRequest whose absent fields mean "none".
func createHeartbeatRequest(
	schedule *CheckSchedule, grace, maxRun *int, period *string, confirmation, recovery *int,
) *heartbeatRequest {
	return &heartbeatRequest{
		schedule: OptionalSchedule{Set: schedule != nil, Value: schedule},
		grace:    OptionalInt{Set: grace != nil, Value: grace},
		maxRun:   OptionalInt{Set: maxRun != nil, Value: maxRun},
		period:   period, confirmation: confirmation, recovery: recovery,
	}
}

func (r *heartbeatRequest) isEmpty() bool {
	return !r.schedule.Set && !r.grace.Set && !r.maxRun.Set
}

func (r *heartbeatRequest) hasPeriod() bool {
	return r.period != nil && *r.period != ""
}

// heartbeatOutcome is what a request makes of a heartbeat.
type heartbeatOutcome struct {
	settings models.HeartbeatSettings
	// period is the longest gap of the cron. Nil without a cron.
	period *timeutils.Duration
	// confirmation and recovery are what the evaluation mode imposes. Nil: what
	// the request says.
	confirmation, recovery *int
	// reschedule is set when other occurrences are awaited than before.
	reschedule bool
}

// resolveHeartbeat validates the heartbeat fields of a request against the
// stored check (nil for a new one) and returns the settings to store. The
// outcome is nil when the request does not concern them.
func resolveHeartbeat(checkType string, stored *models.Check, req *heartbeatRequest) (*heartbeatOutcome, error) {
	var before models.HeartbeatSettings
	if stored != nil {
		before = stored.HeartbeatSettings
	}

	if checkerdef.CheckType(checkType) != checkerdef.CheckTypeHeartbeat {
		return nil, refuseHeartbeatFields(req)
	}

	if req.isEmpty() && !before.ByDeadline() {
		return nil, nil //nolint:nilnil // nil means "does not concern them"
	}

	out := &heartbeatOutcome{settings: before}
	if err := out.applySchedule(req); err != nil {
		return nil, err
	}

	if err := out.applyLimits(req); err != nil {
		return nil, err
	}

	if err := out.applyIncidentPeriods(checkType, before.ByDeadline(), req); err != nil {
		return nil, err
	}

	out.reschedule = !before.SameSchedule(&out.settings)

	return out, nil
}

// refuseHeartbeatFields refuses the fields on another check type. An explicit
// null asks for nothing.
func refuseHeartbeatFields(req *heartbeatRequest) error {
	for field, present := range map[string]bool{
		fieldSchedule:      req.schedule.Value != nil,
		fieldGraceSeconds:  req.grace.Value != nil,
		fieldMaxRunSeconds: req.maxRun.Value != nil,
	} {
		if present {
			return checkerdef.NewConfigError(field, "is only for heartbeat checks")
		}
	}

	return nil
}

// applySchedule sets the cron and its timezone, and the period they give.
func (o *heartbeatOutcome) applySchedule(req *heartbeatRequest) error {
	hadCron := o.settings.CronExpression != nil

	if req.schedule.Set {
		o.settings.CronExpression, o.settings.CronTimezone = nil, nil

		if value := req.schedule.Value; value != nil {
			cron, timezone := strings.TrimSpace(value.Cron), strings.TrimSpace(value.Timezone)
			if timezone == "" {
				timezone = defaultScheduleTimezone
			}

			o.settings.CronExpression, o.settings.CronTimezone = &cron, &timezone
		}
	}

	if o.settings.CronExpression == nil {
		if hadCron && !req.hasPeriod() {
			return checkerdef.NewConfigError(fieldPeriod, "is required to go back to a regular interval")
		}

		return nil
	}

	if req.hasPeriod() {
		return checkerdef.NewConfigError(fieldPeriod,
			"cannot be set with a schedule: it is computed from the cron expression. "+
				"Send \"schedule\": null with the period to go back to a regular interval")
	}

	cron, err := parseSchedule(*o.settings.CronExpression, *o.settings.CronTimezone)
	if err != nil {
		return err
	}

	_, longest := cron.Gaps()
	period := timeutils.Duration(longest)
	o.period = &period

	return nil
}

// parseSchedule parses a cron and its timezone, naming the field at fault.
func parseSchedule(expression, timezone string) (*cronexpr.Schedule, error) {
	cron, err := cronexpr.Parse(expression)
	if err != nil {
		return nil, checkerdef.NewConfigError(fieldScheduleCron, err.Error())
	}

	if _, err = heartbeatschedule.LoadTimezone(timezone); err != nil {
		return nil, checkerdef.NewConfigError(fieldScheduleTimezone,
			err.Error()+": use an IANA name such as Europe/Paris")
	}

	return cron, nil
}

// applyLimits sets the grace time and the run limit.
func (o *heartbeatOutcome) applyLimits(req *heartbeatRequest) error {
	if req.grace.Set {
		o.settings.GraceSeconds = copyIntPtr(req.grace.Value)
	}

	if req.maxRun.Set {
		o.settings.MaxRunSeconds = copyIntPtr(req.maxRun.Value)
	}

	if maxRun := o.settings.MaxRunSeconds; maxRun != nil && (*maxRun < 1 || *maxRun > MaxHeartbeatSeconds) {
		return checkerdef.NewConfigErrorf(fieldMaxRunSeconds, "must be between 1 and %d", MaxHeartbeatSeconds)
	}

	grace := o.settings.GraceSeconds
	if grace == nil {
		return nil
	}

	if *grace < 0 || *grace > MaxHeartbeatSeconds {
		return checkerdef.NewConfigErrorf(fieldGraceSeconds, "must be between 0 and %d", MaxHeartbeatSeconds)
	}

	if o.settings.CronExpression == nil {
		return nil
	}

	cron, err := parseSchedule(*o.settings.CronExpression, *o.settings.CronTimezone)
	if err != nil {
		return err
	}

	return validateGrace(cron, *grace)
}

// validateGrace refuses a grace that would end after the next occurrence.
func validateGrace(cron *cronexpr.Schedule, grace int) error {
	shortest, _ := cron.Gaps()
	if time.Duration(grace)*time.Second >= shortest {
		return checkerdef.NewConfigErrorf(fieldGraceSeconds,
			"must be shorter than the shortest time between two occurrences, %s",
			formatDurationSecondsCompact(int(shortest.Seconds())))
	}

	return nil
}

// applyIncidentPeriods holds the confirmation and the recovery at 0 for a check
// evaluated by deadline: no second result comes to confirm the first. Leaving
// the mode without values gives those of a new check.
func (o *heartbeatOutcome) applyIncidentPeriods(checkType string, wasByDeadline bool, req *heartbeatRequest) error {
	if o.settings.ByDeadline() {
		for field, value := range map[string]*int{
			fieldConfirmationPeriodSeconds: req.confirmation,
			fieldRecoveryPeriodSeconds:     req.recovery,
		} {
			if value != nil && *value != 0 {
				return checkerdef.NewConfigError(field, "must be 0 with a schedule or a grace time: "+
					"the incident opens at the end of the grace time and closes at the first good signal")
			}
		}

		o.confirmation, o.recovery = new(int), new(int)

		return nil
	}

	if !wasByDeadline {
		return nil
	}

	defaults := models.NewCheck("", "", checkType)
	o.confirmation, o.recovery = &defaults.ConfirmationPeriodSeconds, &defaults.RecoveryPeriodSeconds

	if seconds, ok := defaultConfirmationForType(checkType); ok {
		o.confirmation = &seconds
	}

	if req.confirmation != nil {
		o.confirmation = req.confirmation
	}

	if req.recovery != nil {
		o.recovery = req.recovery
	}

	return nil
}

// applyToCreate writes the outcome on a check not stored yet.
func (o *heartbeatOutcome) applyToCreate(check *models.Check) {
	if o == nil {
		return
	}

	check.HeartbeatSettings = o.settings
	if o.period != nil {
		check.Period = *o.period
	}

	if o.confirmation != nil {
		check.ConfirmationPeriodSeconds = *o.confirmation
	}

	if o.recovery != nil {
		check.RecoveryPeriodSeconds = *o.recovery
	}

	check.ExpectedAt = firstExpected(check, time.Now())
}

// applyToUpdate writes the outcome on the update of a stored check.
func (o *heartbeatOutcome) applyToUpdate(check *models.Check, update *models.CheckUpdate) {
	if o == nil {
		return
	}

	if o.period != nil {
		update.Period = o.period
	}

	if o.confirmation != nil {
		update.ConfirmationPeriodSeconds = o.confirmation
	}

	if o.recovery != nil {
		update.RecoveryPeriodSeconds = o.recovery
	}

	if check.Equal(&o.settings) {
		return
	}

	update.Heartbeat = &models.HeartbeatUpdate{HeartbeatSettings: o.settings, Reschedule: o.reschedule}

	if o.reschedule {
		after := *check
		after.HeartbeatSettings = o.settings
		update.Heartbeat.ExpectedAt = firstExpected(&after, time.Now())
	}
}

// firstExpected is the occurrence a check awaits from now on. Nil without a
// cron, and for a check that is off.
func firstExpected(check *models.Check, now time.Time) *time.Time {
	if !check.Enabled {
		return nil
	}

	sched, err := heartbeatschedule.For(check)
	if err != nil {
		return nil
	}

	return sched.First(&check.HeartbeatState, now)
}

// appendHeartbeatFinding checks the heartbeat fields of a request.
func appendHeartbeatFinding(findings []requestFieldFinding, values *requestFieldValues) []requestFieldFinding {
	if values.Heartbeat == nil {
		return findings
	}

	checkType := values.Type
	if values.Stored != nil {
		checkType = values.Stored.Type
	}

	_, err := resolveHeartbeat(checkType, values.Stored, values.Heartbeat)
	if err == nil {
		return findings
	}

	finding := requestFieldFinding{Name: fieldSchedule, Code: CodeInvalidSchedule, Message: err.Error(), Err: err}
	if configErr := checkerdef.IsConfigError(err); configErr != nil {
		finding.Name, finding.Message = configErr.Parameter, configErr.Message
	}

	return append(findings, finding)
}

// scheduleOf is the schedule of a check as the API shows it, nil without one.
func scheduleOf(settings *models.HeartbeatSettings) *CheckSchedule {
	if settings.CronExpression == nil || settings.CronTimezone == nil {
		return nil
	}

	return &CheckSchedule{Cron: *settings.CronExpression, Timezone: *settings.CronTimezone}
}

// heartbeatResponse is the live state of a heartbeat, nil for another type.
func heartbeatResponse(check *models.Check, now time.Time) *CheckHeartbeatResponse {
	if checkerdef.CheckType(check.Type) != checkerdef.CheckTypeHeartbeat {
		return nil
	}

	state := &check.HeartbeatState
	out := &CheckHeartbeatResponse{LastBeatAt: state.LastBeatAt, RunStartedAt: heartbeatschedule.RunStartedAt(state)}

	sched, err := heartbeatschedule.For(check)
	if err != nil || !check.Enabled {
		return out
	}

	byDeadline := check.HeartbeatByDeadline()
	if byDeadline || state.LastBeatAt != nil {
		out.ExpectedAt = sched.Expected(state, now)
	}

	if byDeadline || out.RunStartedAt != nil {
		if deadline := sched.Deadline(state, now); !deadline.IsZero() {
			out.DeadlineAt = &deadline
		}
	}

	return out
}

// SchedulePreviewRequest is the query of the schedule preview.
type SchedulePreviewRequest struct {
	Cron         string
	Timezone     string
	GraceSeconds int
}

// ScheduleOccurrence is one occurrence of a cron and its deadline.
type ScheduleOccurrence struct {
	ExpectedAt time.Time `json:"expectedAt"`
	DeadlineAt time.Time `json:"deadlineAt"`
}

// SchedulePreviewResponse is what a cron gives, from now.
type SchedulePreviewResponse struct {
	Occurrences        []ScheduleOccurrence `json:"occurrences"`
	ShortestGapSeconds int                  `json:"shortestGapSeconds"`
	LongestGapSeconds  int                  `json:"longestGapSeconds"`
}

// PreviewSchedule returns the next occurrences of a cron, or the error a check
// with the same schedule would get.
func (s *Service) PreviewSchedule(
	ctx context.Context, orgSlug string, req *SchedulePreviewRequest, now time.Time,
) (*SchedulePreviewResponse, error) {
	if _, err := s.db.GetOrganizationBySlug(ctx, orgSlug); err != nil {
		return nil, ErrOrganizationNotFound
	}

	out, err := resolveHeartbeat(string(checkerdef.CheckTypeHeartbeat), nil, createHeartbeatRequest(
		&CheckSchedule{Cron: req.Cron, Timezone: req.Timezone}, &req.GraceSeconds, nil, nil, nil, nil))
	if err != nil {
		return nil, err
	}

	cron, err := cronexpr.Parse(*out.settings.CronExpression)
	if err != nil {
		return nil, fmt.Errorf("parse the cron: %w", err)
	}

	loc, err := heartbeatschedule.LoadTimezone(*out.settings.CronTimezone)
	if err != nil {
		return nil, fmt.Errorf("load the timezone: %w", err)
	}

	shortest, longest := cron.Gaps()
	preview := &SchedulePreviewResponse{
		Occurrences:        make([]ScheduleOccurrence, 0, previewOccurrences),
		ShortestGapSeconds: int(shortest.Seconds()),
		LongestGapSeconds:  int(longest.Seconds()),
	}

	grace := time.Duration(req.GraceSeconds) * time.Second
	for at := cron.Next(now, loc); !at.IsZero() && len(preview.Occurrences) < previewOccurrences; at = cron.Next(at, loc) {
		preview.Occurrences = append(preview.Occurrences, ScheduleOccurrence{ExpectedAt: at, DeadlineAt: at.Add(grace)})
	}

	return preview, nil
}
