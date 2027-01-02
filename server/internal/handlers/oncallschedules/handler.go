package oncallschedules

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/middleware"
	"github.com/fclairamb/solidping/server/internal/oncall"
)

// Handler exposes the on-call schedule REST API.
type Handler struct {
	base.HandlerBase
	svc   *Service
	dbSvc db.Service
}

// NewHandler builds the handler.
func NewHandler(svc *Service, dbSvc db.Service, cfg *config.Config) *Handler {
	return &Handler{
		HandlerBase: base.NewHandlerBase(cfg),
		svc:         svc,
		dbSvc:       dbSvc,
	}
}

// jsonDataKey is the wrapper key used for list responses, per the project
// convention "never return an array directly".
const jsonDataKey = "data"

// scheduleResponse is the JSON shape returned to the client.
type scheduleResponse struct {
	UID             string    `json:"uid"`
	Name            string    `json:"name"`
	Description     *string   `json:"description,omitempty"`
	Timezone        string    `json:"timezone"`
	RotationType    string    `json:"rotationType"`
	HandoffTime     string    `json:"handoffTime"`
	HandoffWeekday  *int      `json:"handoffWeekday,omitempty"`
	StartAt         time.Time `json:"startAt"`
	ICalEnabled     bool      `json:"icalEnabled"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
	UserUIDs        []string  `json:"userUids,omitempty"`
	CurrentlyOnCall *userRef  `json:"currentlyOnCall,omitempty"`

	// ActiveHours are the hours covered, null for always.
	ActiveHours models.ActiveHours `json:"activeHours"`
	// OffHoursScheduleUID is the schedule that answers outside them.
	OffHoursScheduleUID *string `json:"offHoursScheduleUid"`
	// NextActiveAt is only set when nobody is on call because of the hours.
	NextActiveAt *time.Time `json:"nextActiveAt,omitempty"`
}

type userRef struct {
	UID   string `json:"uid"`
	Name  string `json:"name"`
	Email string `json:"email"`
	// ScheduleUID is the schedule of the chain that answered.
	ScheduleUID string `json:"scheduleUid"`
}

// toScheduleResponse builds the response for a schedule, with who is on call now.
func (h *Handler) toScheduleResponse(
	req *http.Request, schedule *models.OnCallSchedule, userUIDs []string,
) *scheduleResponse {
	response := &scheduleResponse{
		UID:            schedule.UID,
		Name:           schedule.Name,
		Description:    schedule.Description,
		Timezone:       schedule.Timezone,
		RotationType:   string(schedule.RotationType),
		HandoffTime:    schedule.HandoffTime,
		HandoffWeekday: schedule.HandoffWeekday,
		StartAt:        schedule.StartAt,
		ICalEnabled:    schedule.ICalSecret != nil,
		CreatedAt:      schedule.CreatedAt,
		UpdatedAt:      schedule.UpdatedAt,
		UserUIDs:       userUIDs,

		ActiveHours:         schedule.ActiveHours,
		OffHoursScheduleUID: schedule.OffHoursScheduleUID,
	}

	var outside *oncall.OutsideHoursError

	answer, err := h.svc.Answer(req.Context(), schedule.UID, time.Now())

	switch {
	case err == nil:
		response.CurrentlyOnCall = &userRef{
			UID: answer.User.UID, Name: answer.User.Name, Email: answer.User.Email, ScheduleUID: answer.Schedule.UID,
		}
	case errors.As(err, &outside):
		response.NextActiveAt = &outside.NextActiveAt
	}

	return response
}

func (h *Handler) handleError(writer http.ResponseWriter, request *http.Request, err error) error {
	switch {
	case errors.Is(err, ErrScheduleNotFound):
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeNotFound, "On-call schedule not found")
	case errors.Is(err, ErrOverrideNotFound):
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeNotFound, "On-call override not found")
	case errors.Is(err, ErrInvalidTimezone),
		errors.Is(err, ErrInvalidHandoffTime),
		errors.Is(err, ErrWeekdayRequired),
		errors.Is(err, ErrWeekdayUnused),
		errors.Is(err, ErrInvalidWeekday),
		errors.Is(err, ErrInvalidRotationType),
		errors.Is(err, ErrStartTooOld),
		errors.Is(err, ErrOverrideEndBeforeStart),
		errors.Is(err, oncall.ErrInvalidHours),
		errors.Is(err, ErrOffHoursWithoutHours),
		errors.Is(err, ErrOffHoursItself),
		errors.Is(err, ErrOffHoursUnknown),
		errors.Is(err, ErrOffHoursLoop),
		errors.Is(err, ErrUserNotInOrganization):
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, err.Error())
	case errors.Is(err, ErrScheduleTakesOver):
		return h.WriteError(writer, http.StatusConflict, base.ErrorCodeConflict, err.Error())
	case errors.Is(err, ErrScheduleHasNoUsers),
		errors.Is(err, ErrScheduleNotYetActive):
		return h.WriteError(writer, http.StatusUnprocessableEntity, base.ErrorCodeValidationError, err.Error())
	default:
		return h.WriteInternalError(writer, request, err)
	}
}

func (h *Handler) currentUserUID(req *http.Request) string {
	if user, ok := middleware.GetUserFromContext(req.Context()); ok && user != nil {
		return user.UID
	}

	return ""
}

// resolveOrgUID maps the URL :org slug to the organization UID. Centralizes
// the lookup so each handler doesn't repeat the slug→UID dance.
func (h *Handler) resolveOrgUID(req *http.Request) (string, error) {
	org, err := h.dbSvc.GetOrganizationBySlug(req.Context(), httpx.Param(req, "org"))
	if err != nil {
		return "", err
	}

	return org.UID, nil
}

func (h *Handler) userUIDs(req *http.Request, scheduleUID string) []string {
	roster, err := h.svc.ListUsers(req.Context(), scheduleUID)
	if err != nil {
		return nil
	}

	uids := make([]string, 0, len(roster))
	for _, entry := range roster {
		uids = append(uids, entry.UserUID)
	}

	return uids
}

// ListSchedules handles GET /api/v1/orgs/:org/on-call-schedules.
func (h *Handler) ListSchedules(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}

	schedules, err := h.svc.ListSchedules(req.Context(), orgUID)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	out := make([]*scheduleResponse, 0, len(schedules))
	for _, schedule := range schedules {
		out = append(out, h.toScheduleResponse(req, schedule, h.userUIDs(req, schedule.UID)))
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{jsonDataKey: out})
}

// CreateScheduleBody mirrors the POST body documented in the spec.
type CreateScheduleBody struct {
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Timezone       string    `json:"timezone"`
	RotationType   string    `json:"rotationType"`
	HandoffTime    string    `json:"handoffTime"`
	HandoffWeekday *int      `json:"handoffWeekday"`
	StartAt        time.Time `json:"startAt"`
	UserUIDs       []string  `json:"userUids"`

	ActiveHours         models.ActiveHours `json:"activeHours"`
	OffHoursScheduleUID *string            `json:"offHoursScheduleUid"`
}

func (b *CreateScheduleBody) input(orgUID string) *CreateScheduleInput {
	return &CreateScheduleInput{
		OrganizationUID: orgUID,
		Name:            b.Name,
		Description:     b.Description,
		Timezone:        b.Timezone,
		RotationType:    models.RotationType(b.RotationType),
		HandoffTime:     b.HandoffTime,
		HandoffWeekday:  b.HandoffWeekday,
		StartAt:         b.StartAt,
		UserUIDs:        b.UserUIDs,

		ActiveHours:         b.ActiveHours,
		OffHoursScheduleUID: b.OffHoursScheduleUID,
	}
}

// CreateSchedule handles POST /api/v1/orgs/:org/on-call-schedules.
func (h *Handler) CreateSchedule(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}

	var body CreateScheduleBody
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid JSON body")
	}

	schedule, err := h.svc.CreateSchedule(req.Context(), body.input(orgUID))
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusCreated, h.toScheduleResponse(req, schedule, body.UserUIDs))
}

// GetSchedule handles GET /api/v1/orgs/:org/on-call-schedules/:uid.
func (h *Handler) GetSchedule(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, h.toScheduleResponse(req, schedule, h.userUIDs(req, schedule.UID)))
}

// UpdateScheduleBody is the partial-update payload.
type UpdateScheduleBody struct {
	Name           *string    `json:"name"`
	Description    *string    `json:"description"`
	Timezone       *string    `json:"timezone"`
	RotationType   *string    `json:"rotationType"`
	HandoffTime    *string    `json:"handoffTime"`
	HandoffWeekday *int       `json:"handoffWeekday"`
	StartAt        *time.Time `json:"startAt"`
	UserUIDs       *[]string  `json:"userUids"`

	// Both are left unchanged when absent and cleared by null.
	ActiveHours         optional[models.ActiveHours] `json:"activeHours"`
	OffHoursScheduleUID optional[string]             `json:"offHoursScheduleUid"`
}

// optional is a field of a PATCH body where null is not the same as absent.
type optional[T any] struct {
	set   bool
	value *T
}

// UnmarshalJSON is only called for a field that is present, null included.
func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.set = true

	return json.Unmarshal(data, &o.value)
}

// UpdateSchedule handles PATCH /api/v1/orgs/:org/on-call-schedules/:uid.
func (h *Handler) UpdateSchedule(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	var body UpdateScheduleBody
	if decodeErr := json.NewDecoder(req.Body).Decode(&body); decodeErr != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid JSON body")
	}

	input := &UpdateScheduleInput{
		Name:           body.Name,
		Description:    body.Description,
		Timezone:       body.Timezone,
		HandoffTime:    body.HandoffTime,
		HandoffWeekday: body.HandoffWeekday,
		StartAt:        body.StartAt,
		UserUIDs:       body.UserUIDs,
	}

	if body.ActiveHours.value != nil {
		input.ActiveHours = *body.ActiveHours.value
	}

	input.ClearActiveHours = body.ActiveHours.set && body.ActiveHours.value == nil
	input.OffHoursScheduleUID = body.OffHoursScheduleUID.value
	input.ClearOffHoursScheduleUID = body.OffHoursScheduleUID.set && body.OffHoursScheduleUID.value == nil

	if body.RotationType != nil {
		rt := models.RotationType(*body.RotationType)
		input.RotationType = &rt
	}

	updated, err := h.svc.UpdateSchedule(req.Context(), orgUID, schedule.UID, input)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, h.toScheduleResponse(req, updated, h.userUIDs(req, updated.UID)))
}

// DeleteSchedule handles DELETE /api/v1/orgs/:org/on-call-schedules/:uid.
func (h *Handler) DeleteSchedule(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	if err := h.svc.DeleteSchedule(req.Context(), orgUID, schedule.UID); err != nil {
		return h.handleError(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

// PreviewSchedule handles GET /api/v1/orgs/:org/on-call-schedules/:uid/preview.
func (h *Handler) PreviewSchedule(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	from, window, badWindow := previewWindow(req)
	if badWindow != "" {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, badWindow)
	}

	slots, err := h.svc.Preview(req.Context(), schedule.UID, from, window)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.writeSlots(writer, slots)
}

// PreviewDraftBody is a schedule that is not saved. UID names the schedule being
// edited, if any, so that its overrides count.
type PreviewDraftBody struct {
	CreateScheduleBody

	UID string `json:"uid"`
}

// PreviewDraft handles POST /api/v1/orgs/:org/on-call-schedules/preview. It
// answers like PreviewSchedule and writes nothing.
func (h *Handler) PreviewDraft(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}

	var body PreviewDraftBody
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid JSON body")
	}

	from, window, badWindow := previewWindow(req)
	if badWindow != "" {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, badWindow)
	}

	slots, err := h.svc.PreviewDraft(req.Context(), body.UID, body.input(orgUID), from, window)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.writeSlots(writer, slots)
}

// previewWindow reads the from and days parameters of a preview. The string is
// the message of a 400, empty when they are valid.
func previewWindow(req *http.Request) (time.Time, time.Duration, string) {
	from := time.Now()

	if value := req.URL.Query().Get("from"); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return from, 0, "Invalid 'from' timestamp"
		}

		from = parsed
	}

	days := 14

	if value := req.URL.Query().Get("days"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 365 {
			return from, 0, "Invalid 'days' parameter"
		}

		days = parsed
	}

	return from, time.Duration(days) * 24 * time.Hour, ""
}

func (h *Handler) writeSlots(writer http.ResponseWriter, slots []oncall.Slot) error {
	type previewSlotJSON struct {
		// UserUID is null when nobody is on call, and then so is ScheduleUID.
		UserUID     *string   `json:"userUid"`
		From        time.Time `json:"from"`
		To          time.Time `json:"to"`
		ScheduleUID *string   `json:"scheduleUid"`
		OverrideUID *string   `json:"overrideUid"`
	}

	out := make([]previewSlotJSON, 0, len(slots))

	for i := range slots {
		slot := previewSlotJSON{From: slots[i].From, To: slots[i].To}

		if slots[i].User != nil {
			slot.UserUID, slot.ScheduleUID = &slots[i].User.UID, &slots[i].Schedule.UID
		}

		if slots[i].Override != nil {
			slot.OverrideUID = &slots[i].Override.UID
		}

		out = append(out, slot)
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{jsonDataKey: out})
}

// ListOverrides handles GET /api/v1/orgs/:org/on-call-schedules/:uid/overrides.
func (h *Handler) ListOverrides(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	var from, until *time.Time

	if v := req.URL.Query().Get("from"); v != "" {
		parsed, perr := time.Parse(time.RFC3339, v)
		if perr != nil {
			return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid 'from'")
		}

		from = &parsed
	}

	if v := req.URL.Query().Get("until"); v != "" {
		parsed, perr := time.Parse(time.RFC3339, v)
		if perr != nil {
			return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid 'until'")
		}

		until = &parsed
	}

	overrides, err := h.svc.ListOverrides(req.Context(), schedule.UID, from, until)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{jsonDataKey: overrides})
}

// CreateOverrideBody is the POST body for an override.
type CreateOverrideBody struct {
	UserUID string    `json:"userUid"`
	StartAt time.Time `json:"startAt"`
	EndAt   time.Time `json:"endAt"`
	Reason  string    `json:"reason"`
}

// CreateOverride handles POST /api/v1/orgs/:org/on-call-schedules/:uid/overrides.
func (h *Handler) CreateOverride(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	var body CreateOverrideBody
	if decodeErr := json.NewDecoder(req.Body).Decode(&body); decodeErr != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid JSON body")
	}

	override, createErr := h.svc.CreateOverride(req.Context(), &CreateOverrideInput{
		OrganizationUID: orgUID,
		ScheduleUID:     schedule.UID,
		UserUID:         body.UserUID,
		StartAt:         body.StartAt,
		EndAt:           body.EndAt,
		Reason:          body.Reason,
		CreatedByUID:    h.currentUserUID(req),
	})
	if createErr != nil {
		return h.handleError(writer, req, createErr)
	}

	return h.WriteJSON(writer, http.StatusCreated, override)
}

// DeleteOverride handles DELETE /api/v1/orgs/:org/on-call-schedules/:uid/overrides/:overrideUid.
func (h *Handler) DeleteOverride(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}

	uid := httpx.Param(req, "uid")
	overrideUID := httpx.Param(req, "overrideUid")

	if err := h.svc.DeleteOverride(req.Context(), orgUID, uid, overrideUID); err != nil {
		return h.handleError(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

// EnableICalFeed handles POST /api/v1/orgs/:org/on-call-schedules/:uid/ical-feed/enable.
func (h *Handler) EnableICalFeed(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	secret, err := h.svc.EnableICalFeed(req.Context(), orgUID, schedule.UID)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{
		"secret": secret,
		"url":    "/api/v1/on-call-schedules/" + secret + "/feed.ics",
	})
}

// RotateICalFeed handles POST /api/v1/orgs/:org/on-call-schedules/:uid/ical-feed/rotate.
// Replaces the existing secret with a fresh one; subscribers on the old URL
// start receiving 410 immediately.
func (h *Handler) RotateICalFeed(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}

	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	secret, err := h.svc.RotateICalFeed(req.Context(), orgUID, schedule.UID)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{
		"secret": secret,
		"url":    "/api/v1/on-call-schedules/" + secret + "/feed.ics",
	})
}

// DisableICalFeed handles POST /api/v1/orgs/:org/on-call-schedules/:uid/ical-feed/disable.
func (h *Handler) DisableICalFeed(writer http.ResponseWriter, req *http.Request) error {
	orgUID, orgErr := h.resolveOrgUID(req)
	if orgErr != nil {
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	}
	uid := httpx.Param(req, "uid")

	schedule, err := h.svc.GetScheduleByUID(req.Context(), orgUID, uid)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	if err := h.svc.DisableICalFeed(req.Context(), orgUID, schedule.UID); err != nil {
		return h.handleError(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}
