package scim

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

const (
	paramOrg      = "org"
	paramID       = "id"
	paramTokenUID = "tokenUid"
)

type orgContextKey struct{}

// Handler serves the SCIM protocol (/orgs/:org/scim/v2) and the settings of the
// connection (/orgs/:org/scim).
type Handler struct {
	base.HandlerBase

	svc *Service
}

// NewHandler constructs a Handler.
func NewHandler(svc *Service, cfg *config.Config) *Handler {
	return &Handler{HandlerBase: base.NewHandlerBase(cfg), svc: svc}
}

// Status describes the connection of the organization.
func (h *Handler) Status(writer http.ResponseWriter, req *http.Request) error {
	status, err := h.svc.Status(req.Context(), httpx.Param(req, paramOrg))
	if err != nil {
		return h.settingsError(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, status)
}

// CreateToken creates a token for the identity provider. The first one connects it.
func (h *Handler) CreateToken(writer http.ResponseWriter, req *http.Request) error {
	actorUID := audit.ActorFromContext(req.Context()).UserUID

	var body CreateTokenRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, "Invalid JSON body")
	}

	token, err := h.svc.CreateToken(req.Context(), httpx.Param(req, paramOrg), actorUID, body)
	if err != nil {
		return h.settingsError(writer, req, err)
	}

	writer.Header().Set("Cache-Control", "no-store")

	return h.WriteJSON(writer, http.StatusCreated, token)
}

// RevokeToken ends one token of the identity provider.
func (h *Handler) RevokeToken(writer http.ResponseWriter, req *http.Request) error {
	err := h.svc.RevokeToken(req.Context(), httpx.Param(req, paramOrg), httpx.Param(req, paramTokenUID))
	if err != nil {
		return h.settingsError(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

// Disconnect ends the connection.
func (h *Handler) Disconnect(writer http.ResponseWriter, req *http.Request) error {
	if err := h.svc.Disconnect(req.Context(), httpx.Param(req, paramOrg)); err != nil {
		return h.settingsError(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

func (h *Handler) settingsError(writer http.ResponseWriter, req *http.Request, err error) error {
	switch {
	case errors.Is(err, ErrOrganizationNotFound):
		return h.WriteErrorErr(writer, req, http.StatusNotFound,
			base.ErrorCodeOrganizationNotFound, "Organization not found", err)
	case errors.Is(err, ErrNotConnected):
		return h.WriteErrorErr(writer, req, http.StatusNotFound,
			base.ErrorCodeNotFound, "No identity provider is connected", err)
	case errors.Is(err, ErrTokenNotFound):
		return h.WriteErrorErr(writer, req, http.StatusNotFound, base.ErrorCodeNotFound, "SCIM token not found", err)
	case errors.Is(err, ErrInvalidToken):
		return h.WriteErrorErr(writer, req, http.StatusBadRequest, base.ErrorCodeValidationError, err.Error(), err)
	case errors.Is(err, ErrUnavailable):
		return h.WriteErrorErr(writer, req, http.StatusForbidden,
			base.ErrorCodeSCIMUnavailable, "Verify a domain of your organization before you create a token", err)
	default:
		return h.WriteInternalError(writer, req, err)
	}
}

// RequireToken lets the identity provider of the organization through. Its
// changes are recorded in the audit log as the ones of its service account.
func (h *Handler) RequireToken(next httpx.HandlerFunc) httpx.HandlerFunc {
	return func(writer http.ResponseWriter, req *http.Request) error {
		scheme, token, _ := strings.Cut(req.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			token = ""
		}

		org, account, err := h.svc.Authenticate(req.Context(), httpx.Param(req, paramOrg), strings.TrimSpace(token))
		if errors.Is(err, ErrUnauthorized) {
			writer.Header().Set("WWW-Authenticate", `Bearer realm="SolidPing SCIM"`)

			return h.fail(writer, req, &Error{Status: http.StatusUnauthorized, Detail: "Invalid SCIM token"})
		}

		if err != nil {
			return h.fail(writer, req, err)
		}

		actor := audit.ActorFromContext(req.Context())
		actor.Type = models.ActorTypeService
		actor.UserUID = account.UID

		ctx := audit.WithActor(req.Context(), actor)
		req = req.WithContext(context.WithValue(ctx, orgContextKey{}, org))
		req.Body = http.MaxBytesReader(writer, req.Body, maxRequestBodyBytes)

		return next(writer, req)
	}
}

func orgOf(req *http.Request) *models.Organization {
	org, _ := req.Context().Value(orgContextKey{}).(*models.Organization)

	return org
}

// ListUsers serves GET /Users.
func (h *Handler) ListUsers(writer http.ResponseWriter, req *http.Request) error {
	return h.list(writer, req, h.svc.ListUsers)
}

// ListGroups serves GET /Groups.
func (h *Handler) ListGroups(writer http.ResponseWriter, req *http.Request) error {
	return h.list(writer, req, h.svc.ListGroups)
}

func (h *Handler) list(
	writer http.ResponseWriter, req *http.Request,
	find func(context.Context, *models.Organization, ListQuery) (*ListResponse, error),
) error {
	query, err := listQuery(req)
	if err != nil {
		return h.fail(writer, req, err)
	}

	res, err := find(req.Context(), orgOf(req), query)

	return h.answer(writer, req, http.StatusOK, res, err)
}

// GetUser serves GET /Users/:id.
func (h *Handler) GetUser(writer http.ResponseWriter, req *http.Request) error {
	res, err := h.svc.GetUser(req.Context(), orgOf(req), httpx.Param(req, paramID))

	return h.answer(writer, req, http.StatusOK, res, err)
}

// CreateUser serves POST /Users.
func (h *Handler) CreateUser(writer http.ResponseWriter, req *http.Request) error {
	var body map[string]any
	if err := decode(req, &body); err != nil {
		return h.fail(writer, req, err)
	}

	res, err := h.svc.CreateUser(req.Context(), orgOf(req), body)
	if err == nil {
		writer.Header().Set("Location", res.Meta.Location)
	}

	return h.answer(writer, req, http.StatusCreated, res, err)
}

// ReplaceUser serves PUT /Users/:id.
func (h *Handler) ReplaceUser(writer http.ResponseWriter, req *http.Request) error {
	var body map[string]any
	if err := decode(req, &body); err != nil {
		return h.fail(writer, req, err)
	}

	res, err := h.svc.ReplaceUser(req.Context(), orgOf(req), httpx.Param(req, paramID), body)

	return h.answer(writer, req, http.StatusOK, res, err)
}

// PatchUser serves PATCH /Users/:id.
func (h *Handler) PatchUser(writer http.ResponseWriter, req *http.Request) error {
	patch, err := decodePatch(req)
	if err != nil {
		return h.fail(writer, req, err)
	}

	res, err := h.svc.PatchUser(req.Context(), orgOf(req), httpx.Param(req, paramID), patch)

	return h.answer(writer, req, http.StatusOK, res, err)
}

// DeleteUser serves DELETE /Users/:id.
func (h *Handler) DeleteUser(writer http.ResponseWriter, req *http.Request) error {
	return h.done(writer, req, h.svc.DeleteUser(req.Context(), orgOf(req), httpx.Param(req, paramID)))
}

// GetGroup serves GET /Groups/:id.
func (h *Handler) GetGroup(writer http.ResponseWriter, req *http.Request) error {
	res, err := h.svc.GetGroup(req.Context(), orgOf(req), httpx.Param(req, paramID), excludesMembers(req))

	return h.answer(writer, req, http.StatusOK, res, err)
}

// CreateGroup serves POST /Groups.
func (h *Handler) CreateGroup(writer http.ResponseWriter, req *http.Request) error {
	var body map[string]any
	if err := decode(req, &body); err != nil {
		return h.fail(writer, req, err)
	}

	res, err := h.svc.CreateGroup(req.Context(), orgOf(req), body)
	if err == nil {
		writer.Header().Set("Location", res.Meta.Location)
	}

	return h.answer(writer, req, http.StatusCreated, res, err)
}

// ReplaceGroup serves PUT /Groups/:id.
func (h *Handler) ReplaceGroup(writer http.ResponseWriter, req *http.Request) error {
	var body map[string]any
	if err := decode(req, &body); err != nil {
		return h.fail(writer, req, err)
	}

	res, err := h.svc.ReplaceGroup(req.Context(), orgOf(req), httpx.Param(req, paramID), body)

	return h.answer(writer, req, http.StatusOK, res, err)
}

// PatchGroup serves PATCH /Groups/:id. It answers no body: the member list of a
// large group is not worth sending back after each change.
func (h *Handler) PatchGroup(writer http.ResponseWriter, req *http.Request) error {
	patch, err := decodePatch(req)
	if err != nil {
		return h.fail(writer, req, err)
	}

	return h.done(writer, req, h.svc.PatchGroup(req.Context(), orgOf(req), httpx.Param(req, paramID), patch))
}

// DeleteGroup serves DELETE /Groups/:id.
func (h *Handler) DeleteGroup(writer http.ResponseWriter, req *http.Request) error {
	return h.done(writer, req, h.svc.DeleteGroup(req.Context(), orgOf(req), httpx.Param(req, paramID)))
}

// ProviderConfig serves GET /ServiceProviderConfig.
func (h *Handler) ProviderConfig(writer http.ResponseWriter, req *http.Request) error {
	return h.answer(writer, req, http.StatusOK, h.svc.providerConfig(orgOf(req)), nil)
}

// ListResourceTypes serves GET /ResourceTypes.
func (h *Handler) ListResourceTypes(writer http.ResponseWriter, req *http.Request) error {
	return h.documents(writer, req, h.svc.resourceTypes(orgOf(req)))
}

// GetResourceType serves GET /ResourceTypes/:id.
func (h *Handler) GetResourceType(writer http.ResponseWriter, req *http.Request) error {
	return h.document(writer, req, "ResourceType", h.svc.resourceTypes(orgOf(req)))
}

// ListSchemas serves GET /Schemas.
func (h *Handler) ListSchemas(writer http.ResponseWriter, req *http.Request) error {
	return h.documents(writer, req, h.svc.schemas(orgOf(req)))
}

// GetSchema serves GET /Schemas/:id.
func (h *Handler) GetSchema(writer http.ResponseWriter, req *http.Request) error {
	return h.document(writer, req, "Schema", h.svc.schemas(orgOf(req)))
}

func (h *Handler) documents(writer http.ResponseWriter, req *http.Request, documents []any) error {
	list := page(documents, ListQuery{}, func(document any) any { return document })

	return h.answer(writer, req, http.StatusOK, list, nil)
}

func (h *Handler) document(writer http.ResponseWriter, req *http.Request, kind string, documents []any) error {
	uid := httpx.Param(req, paramID)

	for _, document := range documents {
		if fields, ok := document.(map[string]any); ok && fields["id"] == uid {
			return h.answer(writer, req, http.StatusOK, document, nil)
		}
	}

	return h.fail(writer, req, notFound(kind, uid))
}

func listQuery(req *http.Request) (ListQuery, error) {
	values := req.URL.Query()
	query := ListQuery{Filter: values.Get("filter"), StartIndex: 1, ExcludeMembers: excludesMembers(req)}

	if raw := values.Get("startIndex"); raw != "" {
		start, err := strconv.Atoi(raw)
		if err != nil {
			return query, badRequest(scimTypeInvalidValue, "startIndex must be a number")
		}

		query.StartIndex = start
	}

	if raw := values.Get("count"); raw != "" {
		count, err := strconv.Atoi(raw)
		if err != nil {
			return query, badRequest(scimTypeInvalidValue, "count must be a number")
		}

		query.Count = &count
	}

	return query, nil
}

func excludesMembers(req *http.Request) bool {
	for _, name := range strings.Split(req.URL.Query().Get("excludedAttributes"), ",") {
		if normalizePath(name) == attrMembers {
			return true
		}
	}

	return false
}

func decode(req *http.Request, into any) error {
	err := json.NewDecoder(req.Body).Decode(into)

	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &Error{Status: http.StatusRequestEntityTooLarge, Detail: "The request is too large"}
	}

	if err != nil {
		return badRequest(scimTypeInvalidSyntax, "The body must be a JSON object")
	}

	return nil
}

func decodePatch(req *http.Request) (*PatchRequest, error) {
	patch := &PatchRequest{}
	if err := decode(req, patch); err != nil {
		return nil, err
	}

	if len(patch.Operations) == 0 {
		return nil, badRequest(scimTypeInvalidSyntax, "Operations is required")
	}

	if len(patch.Operations) > maxPatchOperations {
		return nil, &Error{Status: http.StatusRequestEntityTooLarge, Detail: "Too many operations in one request"}
	}

	return patch, nil
}

func (h *Handler) done(writer http.ResponseWriter, req *http.Request, err error) error {
	if err != nil {
		return h.fail(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

func (h *Handler) answer(writer http.ResponseWriter, req *http.Request, status int, body any, err error) error {
	if err != nil {
		return h.fail(writer, req, err)
	}

	writer.Header().Set("Content-Type", contentType)
	writer.WriteHeader(status)

	return json.NewEncoder(writer).Encode(body)
}

// fail writes an error in the shape of the protocol (RFC 7644 section 3.12).
func (h *Handler) fail(writer http.ResponseWriter, req *http.Request, err error) error {
	var known *Error
	if !errors.As(err, &known) {
		slog.ErrorContext(req.Context(), "SCIM request failed",
			"method", req.Method, "path", req.URL.Path, "error", err)

		known = &Error{Status: http.StatusInternalServerError, Detail: "Internal error"}
	}

	body := map[string]any{
		keySchemas: []string{schemaError},
		"status":   strconv.Itoa(known.Status),
		"detail":   known.Detail,
	}
	if known.Type != "" {
		body["scimType"] = known.Type
	}

	writer.Header().Set("Content-Type", contentType)
	writer.WriteHeader(known.Status)

	return json.NewEncoder(writer).Encode(body)
}
