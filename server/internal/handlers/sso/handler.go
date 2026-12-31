package sso

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

const (
	paramOrg       = "org"
	paramDomainUID = "domainUid"

	fieldDomain = "domain"
)

// Handler serves the settings and the sign-in.
type Handler struct {
	base.HandlerBase

	svc *Service
	// server serves the connection of the server.
	server bool
}

// NewHandler constructs a Handler.
func NewHandler(svc *Service, cfg *config.Config) *Handler {
	return &Handler{HandlerBase: base.NewHandlerBase(cfg), svc: svc}
}

// ForServer returns the same handlers for the connection of the server.
func (h *Handler) ForServer() *Handler {
	return &Handler{HandlerBase: h.HandlerBase, svc: h.svc, server: true}
}

// scope is the organization whose connection is served, or the server.
func (h *Handler) scope(req *http.Request) string {
	if h.server {
		return serverScope
	}

	if slug := httpx.Param(req, paramOrg); slug != serverScope {
		return slug
	}

	return ""
}

// ListDomains serves GET /orgs/:org/domains.
func (h *Handler) ListDomains(writer http.ResponseWriter, req *http.Request) error {
	domains, err := h.svc.ListDomains(req.Context(), httpx.Param(req, paramOrg))
	if err != nil {
		return h.fail(writer, req, err)
	}

	return h.WriteJSON(writer, http.StatusOK, map[string]any{"data": domains})
}

// GetDomain serves GET /orgs/:org/domains/:domainUid.
func (h *Handler) GetDomain(writer http.ResponseWriter, req *http.Request) error {
	domain, err := h.svc.GetDomain(req.Context(), httpx.Param(req, paramOrg), httpx.Param(req, paramDomainUID))

	return h.answer(writer, req, http.StatusOK, domain, err)
}

// AddDomain serves POST /orgs/:org/domains.
func (h *Handler) AddDomain(writer http.ResponseWriter, req *http.Request) error {
	var body AddDomainRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	domain, err := h.svc.AddDomain(req.Context(), httpx.Param(req, paramOrg), body.Domain)

	return h.answer(writer, req, http.StatusCreated, domain, err)
}

// CheckDomain serves POST /orgs/:org/domains/:domainUid/check.
func (h *Handler) CheckDomain(writer http.ResponseWriter, req *http.Request) error {
	domain, err := h.svc.CheckDomain(req.Context(), httpx.Param(req, paramOrg), httpx.Param(req, paramDomainUID))

	return h.answer(writer, req, http.StatusOK, domain, err)
}

// ListDomainAccounts serves GET /orgs/:org/domains/:domainUid/accounts.
func (h *Handler) ListDomainAccounts(writer http.ResponseWriter, req *http.Request) error {
	accounts, err := h.svc.ListDomainAccounts(
		req.Context(), httpx.Param(req, paramOrg), httpx.Param(req, paramDomainUID))

	return h.answer(writer, req, http.StatusOK, accounts, err)
}

// UpdateDomain serves PATCH /orgs/:org/domains/:domainUid.
func (h *Handler) UpdateDomain(writer http.ResponseWriter, req *http.Request) error {
	var body UpdateDomainRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	domain, err := h.svc.UpdateDomain(
		req.Context(), httpx.Param(req, paramOrg), httpx.Param(req, paramDomainUID), &body)

	return h.answer(writer, req, http.StatusOK, domain, err)
}

// RemoveDomain serves DELETE /orgs/:org/domains/:domainUid.
func (h *Handler) RemoveDomain(writer http.ResponseWriter, req *http.Request) error {
	return h.done(writer, req,
		h.svc.RemoveDomain(req.Context(), httpx.Param(req, paramOrg), httpx.Param(req, paramDomainUID)))
}

func (h *Handler) answer(writer http.ResponseWriter, req *http.Request, status int, data any, err error) error {
	if err != nil {
		return h.fail(writer, req, err)
	}

	return h.WriteJSON(writer, status, data)
}

func (h *Handler) fail(writer http.ResponseWriter, req *http.Request, err error) error {
	if known, answered := h.failConnection(writer, req, err); known {
		return answered
	}

	switch {
	case errors.Is(err, ErrOrganizationNotFound):
		return h.WriteErrorErr(writer, req, http.StatusNotFound,
			base.ErrorCodeOrganizationNotFound, "Organization not found", err)
	case errors.Is(err, ErrDomainNotFound):
		return h.WriteErrorErr(writer, req, http.StatusNotFound, base.ErrorCodeNotFound, "Domain not found", err)
	case errors.Is(err, ErrInvalidDomain):
		return h.invalid(writer, fieldDomain, "INVALID_DOMAIN", err)
	case errors.Is(err, ErrPublicDomain):
		return h.invalid(writer, fieldDomain, "PUBLIC_DOMAIN", err)
	case errors.Is(err, ErrTooManyDomains):
		return h.invalid(writer, fieldDomain, "TOO_MANY_DOMAINS", err)
	case errors.Is(err, ErrDomainExists):
		return h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeConflict, err.Error(), err)
	case errors.Is(err, ErrDomainNotVerified), errors.Is(err, ErrManagingNeedsConnection):
		return h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeConflict, err.Error(), err)
	case errors.Is(err, ErrDomainManaged):
		return h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeDomainManaged, err.Error(), err)
	case errors.Is(err, auth.ErrSSORequiredForActor):
		return h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeSSORequiredForActor,
			"Sign in with the identity provider of the organization first", err)
	case errors.Is(err, ErrDomainHeld):
		return h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeDomainHeld, err.Error(), err)
	default:
		return h.WriteInternalError(writer, req, err)
	}
}

func (h *Handler) invalid(writer http.ResponseWriter, field, code string, err error) error {
	return h.WriteValidationError(writer, "Validation failed", []base.ValidationErrorField{
		{Name: field, Message: err.Error(), Code: code},
	})
}
