package checks

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// PreviewSchedule handles GET /api/v1/orgs/:org/schedule-preview: the next
// occurrences of a cron with their deadlines, or why it is refused.
func (h *Handler) PreviewSchedule(writer http.ResponseWriter, req *http.Request) error {
	query := req.URL.Query()
	preview := SchedulePreviewRequest{Cron: query.Get("cron"), Timezone: query.Get("timezone")}

	if raw := query.Get(fieldGraceSeconds); raw != "" {
		grace, err := strconv.Atoi(raw)
		if err != nil {
			return h.WriteValidationError(writer, "Invalid schedule", []base.ValidationErrorField{
				{Name: fieldGraceSeconds, Message: "must be an integer"},
			})
		}

		preview.GraceSeconds = grace
	}

	result, err := h.svc.PreviewSchedule(req.Context(), httpx.Param(req, "org"), &preview, time.Now())

	switch configErr := checkerdef.IsConfigError(err); {
	case configErr != nil:
		return h.WriteValidationError(writer, "Invalid schedule", []base.ValidationErrorField{
			{Name: configErr.Parameter, Message: configErr.Message},
		})
	case errors.Is(err, ErrOrganizationNotFound):
		return h.WriteError(writer, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found")
	case err != nil:
		return h.WriteInternalError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, result)
}
