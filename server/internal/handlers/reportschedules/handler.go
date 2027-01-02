package reportschedules

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/i18n/recipient"
	"github.com/fclairamb/solidping/server/internal/middleware"
)

const (
	fieldBody      = "body"
	msgInvalidJSON = "Invalid JSON format"
	msgValidation  = "Validation error"
)

// Handler provides HTTP handlers for report-schedule endpoints.
type Handler struct {
	base.HandlerBase
	svc *Service
}

// NewHandler creates a new report-schedules handler.
func NewHandler(service *Service, cfg *config.Config) *Handler {
	return &Handler{HandlerBase: base.NewHandlerBase(cfg), svc: service}
}

// List handles listing an organization's report schedules.
func (h *Handler) List(writer http.ResponseWriter, req *http.Request) error {
	rows, err := h.svc.List(req.Context(), httpx.Param(req, "org"), middleware.CanWriteOrg(req.Context()))
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{"data": rows})
}

// Create handles creating a report schedule.
func (h *Handler) Create(writer http.ResponseWriter, req *http.Request) error {
	var createReq CreateRequest
	if err := json.NewDecoder(req.Body).Decode(&createReq); err != nil {
		return h.WriteValidationError(writer, "Invalid JSON", []base.ValidationErrorField{
			{Name: fieldBody, Message: msgInvalidJSON},
		})
	}

	row, err := h.svc.Create(req.Context(), httpx.Param(req, "org"), &createReq)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusCreated, row)
}

// Get handles retrieving a report schedule.
func (h *Handler) Get(writer http.ResponseWriter, req *http.Request) error {
	row, err := h.svc.Get(
		req.Context(), httpx.Param(req, "org"), httpx.Param(req, "uid"), middleware.CanWriteOrg(req.Context()),
	)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, row)
}

// Update handles updating a report schedule.
func (h *Handler) Update(writer http.ResponseWriter, req *http.Request) error {
	var updateReq UpdateRequest
	if err := json.NewDecoder(req.Body).Decode(&updateReq); err != nil {
		return h.WriteValidationError(writer, "Invalid JSON", []base.ValidationErrorField{
			{Name: fieldBody, Message: msgInvalidJSON},
		})
	}

	row, err := h.svc.Update(req.Context(), httpx.Param(req, "org"), httpx.Param(req, "uid"), updateReq)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, row)
}

// Delete handles deleting a report schedule.
func (h *Handler) Delete(writer http.ResponseWriter, req *http.Request) error {
	if err := h.svc.Delete(req.Context(), httpx.Param(req, "org"), httpx.Param(req, "uid")); err != nil {
		return h.handleError(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

// TestSendRequest optionally overrides the destination of a test send.
type TestSendRequest struct {
	Recipient string `json:"recipient"`
}

// TestSend queues a background job that renders the report and mails it to the
// caller, and answers 202 with the job uid.
//
// The default destination is the AUTHENTICATED CALLER's own address, never the
// schedule's recipient list — "preview this" must not be a button that mails
// the whole distribution list.
func (h *Handler) TestSend(writer http.ResponseWriter, req *http.Request) error {
	var testReq TestSendRequest

	if req.Body != nil {
		// A body is optional here; an unparseable one is simply ignored in
		// favor of the caller's own address.
		_ = json.NewDecoder(req.Body).Decode(&testReq)
	}

	// The caller's own language is the hint for an override address with no
	// account; an address with an account still reads its own.
	input := TestSendInput{Address: testReq.Recipient}

	if user, ok := middleware.GetUserFromContext(req.Context()); ok && user != nil {
		input.Hint = recipient.HintFromUser(user)
		input.CallerEmail = user.Email

		if input.Address == "" {
			input.Address = user.Email
		}
	}

	jobUID, err := h.svc.TestSend(
		req.Context(), httpx.Param(req, "org"), httpx.Param(req, "uid"), input, time.Now(),
	)
	if err != nil {
		return h.handleError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusAccepted, map[string]string{"jobUid": jobUID})
}

// writeTestSendLimited answers a test send over a budget. The dashboard shows
// the title as it is.
func (h *Handler) writeTestSendLimited(
	writer http.ResponseWriter, request *http.Request, limited *TestSendLimitedError,
) error {
	// Rounded up: a client that waits exactly that long gets through.
	seconds := int((limited.RetryAfter + time.Second - 1) / time.Second)
	writer.Header().Set("Retry-After", strconv.Itoa(seconds))

	title := "Too many test reports in this organization"
	if limited.PerAddress {
		title = "Too many test reports to this address"
	}

	unit := "minutes"

	minutes := (seconds + 59) / 60
	if minutes == 1 {
		unit = "minute"
	}

	return h.WriteErrorErr(writer, request, http.StatusTooManyRequests, base.ErrorCodeRateLimited,
		fmt.Sprintf("%s. Try again in %d %s.", title, minutes, unit), limited)
}

func (h *Handler) handleError(writer http.ResponseWriter, request *http.Request, err error) error {
	var limited *TestSendLimitedError

	switch {
	case errors.As(err, &limited):
		return h.writeTestSendLimited(writer, request, limited)
	case errors.Is(err, ErrOrganizationNotFound):
		return h.WriteErrorErr(
			writer, request, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found", err)
	case errors.Is(err, ErrReportScheduleNotFound):
		return h.WriteErrorErr(
			writer, request, http.StatusNotFound, base.ErrorCodeReportScheduleNotFound, "Report schedule not found", err)
	case errors.Is(err, ErrNameRequired):
		return h.WriteValidationError(writer, msgValidation, []base.ValidationErrorField{
			{Name: "name", Message: "Name is required"},
		})
	case errors.Is(err, ErrInvalidFrequency):
		return h.WriteValidationError(writer, msgValidation, []base.ValidationErrorField{
			{Name: "frequency", Message: ErrInvalidFrequency.Error()},
		})
	case errors.Is(err, ErrInvalidTimezone):
		return h.WriteValidationError(writer, msgValidation, []base.ValidationErrorField{
			{Name: "timezone", Message: ErrInvalidTimezone.Error()},
		})
	case errors.Is(err, ErrTooManyRecipients):
		return h.WriteValidationError(writer, msgValidation, []base.ValidationErrorField{
			{Name: "recipients", Message: ErrTooManyRecipients.Error()},
		})
	case errors.Is(err, ErrInvalidRecipient):
		return h.WriteValidationError(writer, msgValidation, []base.ValidationErrorField{
			{Name: "recipients", Message: ErrInvalidRecipient.Error()},
		})
	case errors.Is(err, ErrNoTestRecipient):
		return h.WriteValidationError(writer, msgValidation, []base.ValidationErrorField{
			{Name: "recipient", Message: ErrNoTestRecipient.Error()},
		})
	case errors.Is(err, ErrRecipientSuppressed):
		// 409 CONFLICT, not 400 VALIDATION_ERROR: the request itself is
		// well-formed (a valid, resolvable recipient address) — what
		// conflicts is the org's own suppression-list state, which the
		// caller cannot fix by changing the request body.
		return h.WriteErrorErr(writer, request, http.StatusConflict, base.ErrorCodeConflict,
			"Recipient has unsubscribed and cannot receive a test send", err)
	default:
		return h.WriteInternalError(writer, request, err)
	}
}
