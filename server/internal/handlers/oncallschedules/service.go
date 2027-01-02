// Package oncallschedules implements the on-call schedule domain: CRUD on
// schedules, rosters, and overrides, plus the rotation resolver that
// answers "who is on call right now". Notifications never call this package
// directly — they go through the escalation policies layer (separate spec)
// which uses the Resolver interface here.
package oncallschedules

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/oncall"
)

// Service errors.
var (
	ErrScheduleNotFound       = oncall.ErrScheduleNotFound
	ErrScheduleHasNoUsers     = oncall.ErrNoUsers
	ErrScheduleNotYetActive   = oncall.ErrNotYetActive
	ErrInvalidTimezone        = oncall.ErrInvalidTimezone
	ErrInvalidHandoffTime     = oncall.ErrInvalidClock
	ErrWeekdayRequired        = errors.New("handoffWeekday is required for weekly rotation")
	ErrWeekdayUnused          = errors.New("handoffWeekday is only allowed for weekly rotation")
	ErrInvalidRotationType    = errors.New("rotationType must be 'daily' or 'weekly'")
	ErrInvalidWeekday         = errors.New("handoffWeekday must be between 0 (Mon) and 6 (Sun)")
	ErrOverrideEndBeforeStart = errors.New("override end must be after start")
	ErrOverrideNotFound       = errors.New("on-call override not found")
	ErrUserNotInOrganization  = errors.New("user is not a member of this organization")
	ErrOffHoursWithoutHours   = errors.New("offHoursScheduleUid needs activeHours")
	ErrOffHoursItself         = errors.New("a schedule cannot take over from itself")
	ErrOffHoursUnknown        = errors.New("offHoursScheduleUid is not a schedule of this organization")
	ErrOffHoursLoop           = errors.New("the schedules would take over from each other in a loop")
	ErrScheduleTakesOver      = errors.New("this schedule takes over from others")
	ErrRotationOutOfBounds    = oncall.ErrRotationOutOfBounds
	ErrStartTooOld            = fmt.Errorf("startAt must be less than %d years ago", maxStartAgeYears)
)

// maxStartAgeYears bounds how old the start of a schedule is when it is set: the
// rotation is walked from there, one handoff after the other, to tell who is on
// call.
const maxStartAgeYears = 10

// Service provides on-call schedule management.
type Service struct {
	db db.Service
}

// NewService builds a service with the given database backend.
func NewService(dbService db.Service) *Service {
	return &Service{db: dbService}
}

// CreateScheduleInput captures all the fields needed to create a schedule
// plus its initial roster.
type CreateScheduleInput struct {
	OrganizationUID string
	Name            string
	Description     string
	Timezone        string
	RotationType    models.RotationType
	HandoffTime     string
	HandoffWeekday  *int
	StartAt         time.Time
	UserUIDs        []string
	// ActiveHours are the hours covered, nil for always.
	ActiveHours models.ActiveHours
	// OffHoursScheduleUID answers outside ActiveHours, nil for nobody.
	OffHoursScheduleUID *string
}

// CreateSchedule validates the input, persists the schedule, and writes the
// initial roster.
func (s *Service) CreateSchedule(ctx context.Context, input *CreateScheduleInput) (*models.OnCallSchedule, error) {
	schedule, err := s.buildSchedule(ctx, nil, input)
	if err != nil {
		return nil, err
	}

	if err := s.db.CreateOnCallSchedule(ctx, schedule); err != nil {
		return nil, err
	}

	if len(input.UserUIDs) > 0 {
		if err := s.db.ReplaceOnCallScheduleUsers(ctx, schedule.UID, input.UserUIDs); err != nil {
			return nil, err
		}
	}

	audit.Record(ctx, s.db, input.OrganizationUID, models.EventTypeOnCallScheduleCreated,
		auditTarget(schedule), models.JSONMap{
			"rotation_type": string(schedule.RotationType),
			"timezone":      schedule.Timezone,
			"user_count":    len(input.UserUIDs),
		})

	return schedule, nil
}

// buildSchedule checks the input and returns the schedule it describes, not
// saved. edited is the saved one it changes, if any.
func (s *Service) buildSchedule(
	ctx context.Context, edited *models.OnCallSchedule, input *CreateScheduleInput,
) (*models.OnCallSchedule, error) {
	err := validateScheduleParams(
		input.Timezone, input.RotationType, input.HandoffTime, input.HandoffWeekday,
	)
	if err != nil {
		return nil, err
	}

	if err := validateStart(edited, input.StartAt); err != nil {
		return nil, err
	}

	if err := s.requireMembers(ctx, input.OrganizationUID, input.UserUIDs); err != nil {
		return nil, err
	}

	schedule := models.NewOnCallSchedule(
		input.OrganizationUID, input.Name, input.Timezone, input.RotationType,
	)
	schedule.HandoffTime = input.HandoffTime
	schedule.HandoffWeekday = input.HandoffWeekday
	schedule.StartAt = input.StartAt
	schedule.ActiveHours = input.ActiveHours
	schedule.OffHoursScheduleUID = input.OffHoursScheduleUID

	if edited != nil {
		schedule.UID = edited.UID
	}

	if input.Description != "" {
		schedule.Description = &input.Description
	}

	if err := s.validateHours(ctx, schedule); err != nil {
		return nil, err
	}

	return schedule, nil
}

// validateHours checks the hours of a schedule as it is about to be saved, and
// the schedule that takes over outside them.
func (s *Service) validateHours(ctx context.Context, schedule *models.OnCallSchedule) error {
	if schedule.ActiveHours != nil {
		if err := oncall.ValidateHours(schedule.ActiveHours); err != nil {
			return err
		}
	}

	if schedule.OffHoursScheduleUID == nil {
		return nil
	}

	if schedule.ActiveHours == nil {
		return ErrOffHoursWithoutHours
	}

	if *schedule.OffHoursScheduleUID == schedule.UID {
		return ErrOffHoursItself
	}

	next, err := s.GetScheduleByUID(ctx, schedule.OrganizationUID, *schedule.OffHoursScheduleUID)
	if errors.Is(err, ErrScheduleNotFound) {
		return ErrOffHoursUnknown
	}

	if err != nil {
		return err
	}

	chain, _, err := s.follow(ctx, next)
	if err != nil {
		return err
	}

	// Follow stops before it comes back to a schedule of the chain, so a loop
	// shows as the schedule itself among the ones that take over from it.
	for _, link := range chain {
		if link.UID == schedule.UID {
			return ErrOffHoursLoop
		}
	}

	return nil
}

// requireMembers checks that every user UID is an active member of the
// organization, and a person, so a roster or an override never references, and never
// discloses through the resolver, a user of another organization.
func (s *Service) requireMembers(ctx context.Context, orgUID string, userUIDs []string) error {
	for _, userUID := range userUIDs {
		member, err := s.db.GetMemberByUserAndOrg(ctx, userUID, orgUID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotInOrganization
		}

		if err != nil {
			return err
		}

		// A service account is no one to page (spec 2026-12-11-12).
		if user, errUser := s.db.GetUser(ctx, member.UserUID); errUser == nil && user.IsServiceAccount() {
			return ErrUserNotInOrganization
		}
	}

	return nil
}

// auditTarget names an on-call schedule for the audit trail.
func auditTarget(schedule *models.OnCallSchedule) audit.Target {
	return audit.Target{Type: "oncall_schedule", UID: schedule.UID, Name: schedule.Name}
}

// auditSnapshot is the scalar shape the audit trail diffs an update against.
// The roster is a list, so it is reported as a changed field name (see
// UpdateSchedule) rather than as a from→to pair.
func auditSnapshot(schedule *models.OnCallSchedule) map[string]any {
	description := ""
	if schedule.Description != nil {
		description = *schedule.Description
	}

	weekday := -1
	if schedule.HandoffWeekday != nil {
		weekday = *schedule.HandoffWeekday
	}

	offHoursScheduleUID := ""
	if schedule.OffHoursScheduleUID != nil {
		offHoursScheduleUID = *schedule.OffHoursScheduleUID
	}

	return map[string]any{
		"name":            schedule.Name,
		"description":     description,
		"timezone":        schedule.Timezone,
		"rotation_type":   string(schedule.RotationType),
		"handoff_time":    schedule.HandoffTime,
		"handoff_weekday": weekday,
		"start_at":        schedule.StartAt.UTC().Format(time.RFC3339),

		"active_hours":           describeHours(schedule.ActiveHours),
		"off_hours_schedule_uid": offHoursScheduleUID,
	}
}

// describeHours writes hours as one line, e.g. "Mon,Tue 09:00-18:00; Sat 10:00-12:00".
func describeHours(hours models.ActiveHours) string {
	ranges := make([]string, 0, len(hours))

	for i := range hours {
		days := make([]string, 0, len(hours[i].Days))
		for _, day := range hours[i].Days {
			days = append(days, time.Weekday((day + 1) % 7).String()[:3])
		}

		ranges = append(ranges, strings.Join(days, ",")+" "+hours[i].From+"-"+hours[i].To)
	}

	return strings.Join(ranges, "; ")
}

// GetScheduleByUID returns a schedule by UID within an organization.
func (s *Service) GetScheduleByUID(
	ctx context.Context, orgUID, scheduleUID string,
) (*models.OnCallSchedule, error) {
	schedule, err := s.db.GetOnCallSchedule(ctx, orgUID, scheduleUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleNotFound
	}

	if err != nil {
		return nil, err
	}

	return schedule, nil
}

// ListSchedules returns all schedules for an organization.
func (s *Service) ListSchedules(ctx context.Context, orgUID string) ([]*models.OnCallSchedule, error) {
	return s.db.ListOnCallSchedules(ctx, orgUID)
}

// ListUsers returns the roster ordered by position.
func (s *Service) ListUsers(
	ctx context.Context, scheduleUID string,
) ([]*models.OnCallScheduleUser, error) {
	return s.db.ListOnCallScheduleUsers(ctx, scheduleUID)
}

// UpdateScheduleInput holds optional updates. Use pointers so an explicit
// "set to value" is distinguishable from "leave unchanged".
type UpdateScheduleInput struct {
	Name           *string
	Description    *string
	Timezone       *string
	RotationType   *models.RotationType
	HandoffTime    *string
	HandoffWeekday *int
	StartAt        *time.Time
	UserUIDs       *[]string

	ActiveHours         models.ActiveHours // nil = unchanged
	OffHoursScheduleUID *string

	ClearDescription    bool
	ClearHandoffWeekday bool
	// ClearActiveHours goes back to "always". It also clears the next schedule.
	ClearActiveHours         bool
	ClearOffHoursScheduleUID bool
}

// changesHours tells whether the update touches the hours or the next schedule.
func (u *UpdateScheduleInput) changesHours() bool {
	return u.ActiveHours != nil || u.ClearActiveHours || u.OffHoursScheduleUID != nil || u.ClearOffHoursScheduleUID
}

// validateUpdate checks the schedule as it would be once the update is
// applied, and that a new roster only lists members of the organization.
func (s *Service) validateUpdate(
	ctx context.Context, orgUID string, schedule *models.OnCallSchedule, input *UpdateScheduleInput,
) error {
	timezone := schedule.Timezone
	if input.Timezone != nil {
		timezone = *input.Timezone
	}

	rotation := schedule.RotationType
	if input.RotationType != nil {
		rotation = *input.RotationType
	}

	handoffTime := schedule.HandoffTime
	if input.HandoffTime != nil {
		handoffTime = *input.HandoffTime
	}

	weekday := schedule.HandoffWeekday
	if input.HandoffWeekday != nil {
		weekday = input.HandoffWeekday
	}

	if input.ClearHandoffWeekday {
		weekday = nil
	}

	if validateErr := validateScheduleParams(timezone, rotation, handoffTime, weekday); validateErr != nil {
		return validateErr
	}

	if input.StartAt != nil {
		if startErr := validateStart(schedule, *input.StartAt); startErr != nil {
			return startErr
		}
	}

	if input.changesHours() {
		updated := input.withHours(schedule)

		if hoursErr := s.validateHours(ctx, updated); hoursErr != nil {
			return hoursErr
		}
	}

	if input.UserUIDs != nil {
		if memberErr := s.requireMembers(ctx, orgUID, *input.UserUIDs); memberErr != nil {
			return memberErr
		}
	}

	return nil
}

// withHours is the schedule as the update leaves its hours.
func (u *UpdateScheduleInput) withHours(schedule *models.OnCallSchedule) *models.OnCallSchedule {
	updated := *schedule

	if u.ClearActiveHours {
		updated.ActiveHours, updated.OffHoursScheduleUID = nil, nil
	}

	if u.ActiveHours != nil {
		updated.ActiveHours = u.ActiveHours
	}

	if u.ClearOffHoursScheduleUID {
		updated.OffHoursScheduleUID = nil
	}

	if u.OffHoursScheduleUID != nil {
		updated.OffHoursScheduleUID = u.OffHoursScheduleUID
	}

	return &updated
}

// UpdateSchedule applies a partial update. If UserUIDs is non-nil the
// roster is rewritten; positions reset to the new order.
func (s *Service) UpdateSchedule(
	ctx context.Context, orgUID, scheduleUID string, input *UpdateScheduleInput,
) (*models.OnCallSchedule, error) {
	schedule, err := s.GetScheduleByUID(ctx, orgUID, scheduleUID)
	if err != nil {
		return nil, err
	}

	if validateErr := s.validateUpdate(ctx, orgUID, schedule, input); validateErr != nil {
		return nil, validateErr
	}

	update := &models.OnCallScheduleUpdate{
		Name:                input.Name,
		Description:         input.Description,
		Timezone:            input.Timezone,
		RotationType:        input.RotationType,
		HandoffTime:         input.HandoffTime,
		HandoffWeekday:      input.HandoffWeekday,
		StartAt:             input.StartAt,
		ClearDescription:    input.ClearDescription,
		ClearHandoffWeekday: input.ClearHandoffWeekday,

		ActiveHours:              input.ActiveHours,
		OffHoursScheduleUID:      input.OffHoursScheduleUID,
		ClearActiveHours:         input.ClearActiveHours,
		ClearOffHoursScheduleUID: input.ClearActiveHours || input.ClearOffHoursScheduleUID,
	}

	if updateErr := s.db.UpdateOnCallSchedule(ctx, schedule.UID, update); updateErr != nil {
		return nil, updateErr
	}

	if input.UserUIDs != nil {
		if replaceErr := s.db.ReplaceOnCallScheduleUsers(ctx, schedule.UID, *input.UserUIDs); replaceErr != nil {
			return nil, replaceErr
		}
	}

	refreshed, err := s.GetScheduleByUID(ctx, orgUID, scheduleUID)
	if err != nil {
		return nil, err
	}

	changed, safe := audit.Changes(auditSnapshot(schedule), auditSnapshot(refreshed))

	var extraFields []string
	if input.UserUIDs != nil {
		extraFields = append(extraFields, "users")
	}

	if len(changed) > 0 || len(extraFields) > 0 {
		audit.Record(ctx, s.db, orgUID, models.EventTypeOnCallScheduleUpdated,
			auditTarget(refreshed), audit.ChangePayload(changed, safe, extraFields, nil))
	}

	return refreshed, nil
}

// takesOverFrom returns the names of the schedules that hand over to this one.
func (s *Service) takesOverFrom(ctx context.Context, orgUID, scheduleUID string) ([]string, error) {
	schedules, err := s.db.ListOnCallSchedules(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	var names []string

	for _, schedule := range schedules {
		if schedule.OffHoursScheduleUID != nil && *schedule.OffHoursScheduleUID == scheduleUID {
			names = append(names, schedule.Name)
		}
	}

	return names, nil
}

// DeleteSchedule soft-deletes the schedule. It answers ErrScheduleTakesOver when
// others hand over to it: outside their hours, nobody would be paged.
func (s *Service) DeleteSchedule(ctx context.Context, orgUID, scheduleUID string) error {
	schedule, err := s.GetScheduleByUID(ctx, orgUID, scheduleUID)
	if err != nil {
		return err
	}

	names, err := s.takesOverFrom(ctx, orgUID, schedule.UID)
	if err != nil {
		return err
	}

	if len(names) > 0 {
		return fmt.Errorf("%w outside their hours: %s", ErrScheduleTakesOver, strings.Join(names, ", "))
	}

	if deleteErr := s.db.DeleteOnCallSchedule(ctx, scheduleUID); deleteErr != nil {
		return deleteErr
	}

	audit.Record(ctx, s.db, orgUID, models.EventTypeOnCallScheduleDeleted, auditTarget(schedule), nil)

	return nil
}

// CreateOverrideInput captures the fields for an override.
type CreateOverrideInput struct {
	OrganizationUID string
	ScheduleUID     string
	UserUID         string
	StartAt         time.Time
	EndAt           time.Time
	Reason          string
	CreatedByUID    string
}

// CreateOverride inserts an override on a schedule of the organization. The
// schedule is looked up within the organization and the overriding user must
// be one of its members.
func (s *Service) CreateOverride(
	ctx context.Context, input *CreateOverrideInput,
) (*models.OnCallScheduleOverride, error) {
	if !input.EndAt.After(input.StartAt) {
		return nil, ErrOverrideEndBeforeStart
	}

	schedule, err := s.GetScheduleByUID(ctx, input.OrganizationUID, input.ScheduleUID)
	if err != nil {
		return nil, err
	}

	if err := s.requireMembers(ctx, input.OrganizationUID, []string{input.UserUID}); err != nil {
		return nil, err
	}

	override := models.NewOnCallScheduleOverride(schedule.UID, input.UserUID, input.StartAt, input.EndAt)

	if input.Reason != "" {
		override.Reason = &input.Reason
	}

	if input.CreatedByUID != "" {
		override.CreatedByUID = &input.CreatedByUID
	}

	if err := s.db.CreateOnCallScheduleOverride(ctx, override); err != nil {
		return nil, err
	}

	recordOverrideChange(ctx, s.db, input.OrganizationUID, schedule, override, overrideActionCreated)

	return override, nil
}

// ListOverrides returns the overrides on a schedule, optionally bounded.
func (s *Service) ListOverrides(
	ctx context.Context, scheduleUID string, from, until *time.Time,
) ([]*models.OnCallScheduleOverride, error) {
	return s.db.ListOnCallScheduleOverrides(ctx, scheduleUID, from, until)
}

// DeleteOverride hard-deletes an override of a schedule of the organization.
// The schedule is looked up within the organization and the override within
// the schedule, so an override of another schedule or organization answers
// ErrScheduleNotFound or ErrOverrideNotFound and is left untouched.
//
// The deletion is recorded in the audit trail with the user and the window the
// override covered, so a removed cover can be traced to who removed it.
func (s *Service) DeleteOverride(ctx context.Context, orgUID, scheduleUID, overrideUID string) error {
	schedule, err := s.GetScheduleByUID(ctx, orgUID, scheduleUID)
	if err != nil {
		return err
	}

	override, err := s.db.GetOnCallScheduleOverride(ctx, schedule.UID, overrideUID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOverrideNotFound
	}

	if err != nil {
		return err
	}

	if err := s.db.DeleteOnCallScheduleOverride(ctx, schedule.UID, override.UID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOverrideNotFound
		}

		return err
	}

	recordOverrideChange(ctx, s.db, orgUID, schedule, override, overrideActionDeleted)

	return nil
}

// Values of the override_action audit payload key.
const (
	overrideActionCreated = "created"
	overrideActionDeleted = "deleted"
)

// recordOverrideChange audits an override being added to or removed from a
// schedule. Overrides are a sub-resource of the schedule, so the change is an
// oncall_schedule.updated event on the schedule with "overrides" as the
// changed field, like maintenance_window.updated covers its attached checks.
// The free-text reason is deliberately left out.
func recordOverrideChange(
	ctx context.Context, store audit.EventStore, orgUID string,
	schedule *models.OnCallSchedule, override *models.OnCallScheduleOverride, action string,
) {
	audit.Record(ctx, store, orgUID, models.EventTypeOnCallScheduleUpdated,
		auditTarget(schedule), audit.ChangePayload(nil, nil, []string{"overrides"}, models.JSONMap{
			"override_action":   action,
			"override_uid":      override.UID,
			"override_user_uid": override.UserUID,
			"override_start_at": override.StartAt.UTC().Format(time.RFC3339),
			"override_end_at":   override.EndAt.UTC().Format(time.RFC3339),
		}))
}

// EnableICalFeed creates a fresh secret and stores it. Returns the secret
// for inclusion in the feed URL.
func (s *Service) EnableICalFeed(ctx context.Context, orgUID, scheduleUID string) (string, error) {
	schedule, err := s.GetScheduleByUID(ctx, orgUID, scheduleUID)
	if err != nil {
		return "", err
	}

	secret, err := generateICalSecret()
	if err != nil {
		return "", err
	}

	if err := s.db.UpdateOnCallSchedule(ctx, schedule.UID, &models.OnCallScheduleUpdate{
		ICalSecret: &secret,
	}); err != nil {
		return "", err
	}

	return secret, nil
}

// DisableICalFeed clears the secret. Subscribed clients start returning 410.
func (s *Service) DisableICalFeed(ctx context.Context, orgUID, scheduleUID string) error {
	schedule, err := s.GetScheduleByUID(ctx, orgUID, scheduleUID)
	if err != nil {
		return err
	}

	return s.db.UpdateOnCallSchedule(ctx, schedule.UID, &models.OnCallScheduleUpdate{
		ClearICalSecret: true,
	})
}

// RotateICalFeed replaces the secret with a fresh one. The previous URL
// stops working; clients must re-subscribe with the returned new URL.
func (s *Service) RotateICalFeed(ctx context.Context, orgUID, scheduleUID string) (string, error) {
	// Same shape as Enable — the only semantic difference is "this overwrites
	// any existing secret". Caller decides whether that's what was intended.
	return s.EnableICalFeed(ctx, orgUID, scheduleUID)
}

// LookupScheduleByICalSecret resolves the public feed URL secret to a
// schedule. Used only by the unauthenticated feed handler. Returns
// ErrScheduleNotFound when the secret is empty, unknown, or the schedule
// has been soft-deleted.
func (s *Service) LookupScheduleByICalSecret(ctx context.Context, secret string) (*models.OnCallSchedule, error) {
	schedule, err := s.db.GetOnCallScheduleByICalSecret(ctx, secret)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleNotFound
	}

	if err != nil {
		return nil, err
	}

	return schedule, nil
}

func generateICalSecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ical secret: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// validateStart refuses a start that is too old, unless it is the one the edited
// schedule already has: the dashboard sends it back with every change.
func validateStart(edited *models.OnCallSchedule, startAt time.Time) error {
	if edited != nil && startAt.Equal(edited.StartAt) {
		return nil
	}

	if startAt.Before(time.Now().AddDate(-maxStartAgeYears, 0, 0)) {
		return ErrStartTooOld
	}

	return nil
}

func validateScheduleParams(timezone string, rotation models.RotationType, handoffTime string, weekday *int) error {
	if _, err := time.LoadLocation(timezone); err != nil {
		return ErrInvalidTimezone
	}

	if _, _, err := oncall.ParseClock(handoffTime); err != nil {
		return err
	}

	switch rotation {
	case models.RotationTypeDaily:
		if weekday != nil {
			return ErrWeekdayUnused
		}
	case models.RotationTypeWeekly:
		if weekday == nil {
			return ErrWeekdayRequired
		}

		if *weekday < 0 || *weekday > 6 {
			return ErrInvalidWeekday
		}
	default:
		return ErrInvalidRotationType
	}

	return nil
}
