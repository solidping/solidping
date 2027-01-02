// Package alerts receives the alerts of other tools (spec 2027-01-02-02):
// Alertmanager, Grafana, Datadog, OpenObserve or a script post them to the
// address of an alert source, and each opens, updates or closes an incident.
package alerts

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
	"github.com/fclairamb/solidping/server/internal/handlers/integrations"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// maxBodyBytes bounds a message. A group of 20 instances is about 11 KB.
const maxBodyBytes = 1 << 20

// errUnauthorized covers a wrong or missing token and an unknown source or
// organization alike, so that nobody can list the sources.
var errUnauthorized = errors.New("invalid alert source or token")

// Receiver opens, updates and closes the incident of an alert.
type Receiver interface {
	ReceiveAlert(
		ctx context.Context, source *models.Integration, alert *incidents.SourceAlert,
	) (incidents.AlertResult, *models.Incident, error)
}

// SettingsReader decrypts the settings of an integration.
type SettingsReader interface {
	EffectiveSettings(ctx context.Context, conn *models.Integration) (map[string]any, error)
}

// Handler is the public endpoint of the alert sources.
type Handler struct {
	base.HandlerBase

	db       db.Service
	settings SettingsReader
	receiver Receiver
	cfg      *config.Config
}

// NewHandler creates the alerts handler.
func NewHandler(dbService db.Service, settings SettingsReader, receiver Receiver, cfg *config.Config) *Handler {
	return &Handler{
		HandlerBase: base.NewHandlerBase(cfg), db: dbService, settings: settings, receiver: receiver, cfg: cfg,
	}
}

// response is the answer to an accepted message.
type response struct {
	Result      incidents.AlertResult `json:"result"`
	IncidentUID string                `json:"incidentUid,omitempty"`
}

// Receive handles POST /api/v1/alerts/:org/:source.
func (h *Handler) Receive(writer http.ResponseWriter, req *http.Request) error {
	// The token first: a caller without one must not make the server read 1 MiB.
	source, err := h.authenticate(req)
	if errors.Is(err, errUnauthorized) {
		return h.WriteError(writer, http.StatusUnauthorized, base.ErrorCodeUnauthorized,
			"Unknown alert source or invalid token")
	}

	if err != nil {
		return h.WriteInternalError(writer, req, err)
	}

	if !source.Enabled || !h.cfg.IntegrationTypeAllowed(string(source.Type)) {
		return h.WriteError(writer, http.StatusForbidden, base.ErrorCodeForbidden, "This alert source is disabled")
	}

	// Any Content-Type: `curl -d` sends a form one.
	body, err := io.ReadAll(http.MaxBytesReader(writer, req.Body, maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return h.WriteError(writer, http.StatusRequestEntityTooLarge, base.ErrorCodeValidationError,
				"The alert is larger than 1 MiB")
		}

		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "The body could not be read")
	}

	alert, err := parseAlert(body, source.Name)
	if err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "The body must be a JSON object")
	}

	result, incident, err := h.receiver.ReceiveAlert(req.Context(), source, alert)
	if errors.Is(err, incidents.ErrTooManyOpenAlerts) {
		return h.WriteError(writer, http.StatusTooManyRequests, base.ErrorCodeRateLimited,
			"This alert source already has 100 open incidents")
	}

	if err != nil {
		return h.WriteInternalError(writer, req, err)
	}

	out := response{Result: result}
	if incident != nil {
		out.IncidentUID = incident.UID
	}

	return h.WriteJSON(writer, http.StatusOK, out)
}

// authenticate returns the alert source the path names when the request carries
// its token.
func (h *Handler) authenticate(req *http.Request) (*models.Integration, error) {
	ctx := req.Context()

	token := requestToken(req)
	if token == "" {
		return nil, errUnauthorized
	}

	org, err := h.db.GetOrganizationBySlug(ctx, httpx.Param(req, "org"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errUnauthorized
		}

		return nil, err
	}

	connType := models.ConnectionTypeAlerts

	sources, err := h.db.ListChannels(ctx, &models.ListIntegrationsFilter{OrganizationUID: org.UID, Type: &connType})
	if err != nil {
		return nil, err
	}

	source := findSource(sources, httpx.Param(req, "source"))
	if source == nil {
		return nil, errUnauthorized
	}

	settings, err := h.settings.EffectiveSettings(ctx, source)
	if err != nil {
		return nil, err
	}

	expected, _ := settings[integrations.SettingsKeyAlertToken].(string)
	if expected == "" || !sameToken(token, expected) {
		return nil, errUnauthorized
	}

	return source, nil
}

// findSource finds a source by slug or UID.
func findSource(sources []*models.Integration, identifier string) *models.Integration {
	for _, source := range sources {
		if strings.EqualFold(source.UID, identifier) || (source.Slug != nil && *source.Slug == identifier) {
			return source
		}
	}

	return nil
}

// requestToken reads the bearer token, else the token parameter for the tools
// that cannot set a header.
func requestToken(req *http.Request) string {
	scheme, token, found := strings.Cut(req.Header.Get("Authorization"), " ")
	if found && strings.EqualFold(scheme, "Bearer") {
		if token = strings.TrimSpace(token); token != "" {
			return token
		}
	}

	return req.URL.Query().Get("token")
}

// sameToken compares in constant time; hashing first hides the length too.
func sameToken(got, want string) bool {
	gotSum, wantSum := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))

	return subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) == 1
}
