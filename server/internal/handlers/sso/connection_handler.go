package sso

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/oauthstate"
)

const (
	paramConnectionUID = "uid"
	paramTestUID       = "testUid"
	paramRefusalUID    = "refusalUid"

	// Codes of the sign-in page (web/dash0 lib/oauth-error.ts).
	codeRefused      = "SSO_REFUSED"
	codeNotAvailable = "SSO_NOT_AVAILABLE"
	descNotAvailable = "Single sign-on is not available for this organization"
	codeAccessDenied = "access_denied"
	descAccessDenied = "Sign-in was canceled"

	messageInvalidJSON = "Invalid JSON body"
)

// GetConnection serves GET /orgs/:org/identity-provider.
func (h *Handler) GetConnection(writer http.ResponseWriter, req *http.Request) error {
	connection, err := h.svc.GetConnection(req.Context(), h.scope(req))

	return h.answer(writer, req, http.StatusOK, connection, err)
}

// CreateConnection serves POST /orgs/:org/identity-provider.
func (h *Handler) CreateConnection(writer http.ResponseWriter, req *http.Request) error {
	var body CreateConnectionRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	connection, err := h.svc.CreateConnection(req.Context(), h.scope(req), body)

	return h.answer(writer, req, http.StatusCreated, connection, err)
}

// UpdateConnection serves PATCH /orgs/:org/identity-provider.
func (h *Handler) UpdateConnection(writer http.ResponseWriter, req *http.Request) error {
	var body UpdateConnectionRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	connection, err := h.svc.UpdateConnection(req.Context(), h.scope(req), &body)

	return h.answer(writer, req, http.StatusOK, connection, err)
}

// DeleteConnection serves DELETE /orgs/:org/identity-provider.
func (h *Handler) DeleteConnection(writer http.ResponseWriter, req *http.Request) error {
	return h.done(writer, req, h.svc.DeleteConnection(req.Context(), h.scope(req)))
}

// SaveDraft serves PUT /orgs/:org/identity-provider/draft.
func (h *Handler) SaveDraft(writer http.ResponseWriter, req *http.Request) error {
	var body DraftRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	connection, err := h.svc.SaveDraft(req.Context(), h.scope(req), &body)

	return h.answer(writer, req, http.StatusOK, connection, err)
}

// DropDraft serves DELETE /orgs/:org/identity-provider/draft.
func (h *Handler) DropDraft(writer http.ResponseWriter, req *http.Request) error {
	connection, err := h.svc.DropDraft(req.Context(), h.scope(req))

	return h.answer(writer, req, http.StatusOK, connection, err)
}

// Activate serves POST /orgs/:org/identity-provider/activate.
func (h *Handler) Activate(writer http.ResponseWriter, req *http.Request) error {
	connection, err := h.svc.Activate(req.Context(), h.scope(req))

	return h.answer(writer, req, http.StatusOK, connection, err)
}

// StartTest serves POST /orgs/:org/identity-provider/test. The browser that
// calls it is the one that can finish the test.
func (h *Handler) StartTest(writer http.ResponseWriter, req *http.Request) error {
	if err := auth.CheckOrigin(req, h.svc.Config); err != nil {
		return h.fail(writer, req, err)
	}

	returnTo := ""
	if h.server {
		// The settings of the server are shown inside an organization.
		returnTo = serverSettingsPage(req.URL.Query().Get("org"))
	}

	test, err := h.svc.StartTest(req.Context(), h.scope(req), returnTo)
	if err != nil {
		return h.fail(writer, req, err)
	}

	test.binding.SetCookie(writer, req, flowTTL)

	return h.WriteJSON(writer, http.StatusOK, test)
}

// GetTest serves GET /orgs/:org/identity-provider/test/:testUid.
func (h *Handler) GetTest(writer http.ResponseWriter, req *http.Request) error {
	test, err := h.svc.GetTest(req.Context(), h.scope(req), httpx.Param(req, paramTestUID))

	return h.answer(writer, req, http.StatusOK, test, err)
}

// ListRefusals serves GET /orgs/:org/identity-provider/refusals.
func (h *Handler) ListRefusals(writer http.ResponseWriter, req *http.Request) error {
	refusals, err := h.svc.ListRefusals(req.Context(), h.scope(req))

	return h.answer(writer, req, http.StatusOK, map[string]any{"data": refusals}, err)
}

// ResolveRefusal serves POST /orgs/:org/identity-provider/refusals/:refusalUid/resolve.
func (h *Handler) ResolveRefusal(writer http.ResponseWriter, req *http.Request) error {
	var body ResolveRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	return h.done(writer, req, h.svc.ResolveRefusal(
		req.Context(), h.scope(req), httpx.Param(req, paramRefusalUID), body))
}

func (h *Handler) done(writer http.ResponseWriter, req *http.Request, err error) error {
	if err != nil {
		return h.fail(writer, req, err)
	}

	writer.WriteHeader(http.StatusNoContent)

	return nil
}

// failConnection answers the errors of the connection, and reports whether err
// was one of them.
func (h *Handler) failConnection(writer http.ResponseWriter, req *http.Request, err error) (bool, error) {
	var (
		field   *FieldError
		failure *idp.Error
	)

	switch {
	case errors.As(err, &field):
		return true, h.invalid(writer, field.Field, field.Code, err)
	case errors.As(err, &failure):
		// A test that cannot even start: the provider does not answer any more.
		return true, h.invalid(writer, fieldIssuer, string(failure.Reason), errors.New(issuerMessage(failure))) //nolint:err113,lll // shown as it is
	case errors.Is(err, ErrNoConnection), errors.Is(err, ErrTestNotFound), errors.Is(err, ErrRefusalNotFound),
		errors.Is(err, ErrNoLink):
		return true, h.WriteErrorErr(writer, req, http.StatusNotFound, base.ErrorCodeNotFound, err.Error(), err)
	case errors.Is(err, ErrConnectionManages):
		return true, h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeDomainManaged, err.Error(), err)
	case errors.Is(err, ErrConnectionRequired):
		return true, h.WriteErrorErr(
			writer, req, http.StatusConflict, base.ErrorCodeConnectionRequired, err.Error(), err)
	case errors.Is(err, ErrConnectionExists), errors.Is(err, ErrNotTested), errors.Is(err, ErrNoDraft),
		errors.Is(err, ErrSetByEnvironment), errors.Is(err, auth.ErrOtherAddress):
		return true, h.WriteErrorErr(writer, req, http.StatusConflict, base.ErrorCodeConflict, err.Error(), err)
	}

	return false, nil
}

// Lookup serves POST /auth/sso/lookup.
func (h *Handler) Lookup(writer http.ResponseWriter, req *http.Request) error {
	var body LookupRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteError(writer, http.StatusBadRequest, base.ErrorCodeValidationError, messageInvalidJSON)
	}

	option, err := h.svc.Lookup(req.Context(), strings.TrimSpace(body.Email))

	return h.answer(writer, req, http.StatusOK, option, err)
}

// Login serves GET /auth/sso/:uid/login. It is also the address the tiles of a
// provider open, with the iss, login_hint and target_link_uri of OpenID
// Connect's third-party initiated login.
func (h *Handler) Login(writer http.ResponseWriter, req *http.Request) error {
	if auth.RedirectToBaseURL(writer, req, h.svc.Config) {
		return nil
	}

	ctx, query := req.Context(), req.URL.Query()

	connection, org, err := h.svc.signInTarget(ctx, httpx.Param(req, paramConnectionUID))
	if err != nil || !connection.Active() {
		return auth.RedirectSignInError(writer, req,
			auth.PostLoginRedirect(ctx, "", ""), "", codeNotAvailable, descNotAvailable)
	}

	returnTo := query.Get("redirect_uri")
	if returnTo == "" {
		returnTo = h.svc.ownPath(query.Get("target_link_uri"))
	}

	returnTo = auth.PostLoginRedirect(ctx, returnTo, org.Slug)

	// Another issuer is a link made for another connection.
	if issuer := query.Get("iss"); issuer != "" && !sameIssuer(issuer, connection.Settings.Issuer) {
		return auth.RedirectSignInError(writer, req, returnTo, org.Slug, codeNotAvailable, descNotAvailable)
	}

	target, err := h.svc.StartSignIn(ctx, connection, org, returnTo, query.Get("login_hint"))
	if err != nil {
		failure := idp.AsError(err)

		return h.refused(writer, req, returnTo, org.Slug,
			h.svc.refuse(ctx, connection, failure.Reason, failure.Detail, "", err))
	}

	target.binding.SetCookie(writer, req, flowTTL)
	http.Redirect(writer, req, target.URL, http.StatusFound)

	return nil
}

// ServerCallback serves GET /auth/oidc/callback for the test sign-ins of the
// provider of the server, and leaves the others to next. A provider has one
// redirect URI for both, which must answer before it is put in use.
func (h *Handler) ServerCallback(next httpx.HandlerFunc) httpx.HandlerFunc {
	return func(writer http.ResponseWriter, req *http.Request) error {
		ctx, query := req.Context(), req.URL.Query()
		state := query.Get("state")

		connection, started, err := h.svc.serverTest(ctx, state, oauthstate.SignInBindingFromRequest(req, state))
		if err != nil {
			return next(writer, req)
		}

		oauthstate.TakeSignInBinding(writer, req, state, auth.ServerCallbackURL(h.svc.Config.Server.BaseURL))

		person, err := h.svc.finishAtProvider(ctx, connection, started, query)
		h.svc.finishTest(ctx, &models.Organization{Slug: serverScope}, connection, started, person, err)
		http.Redirect(writer, req, started.ReturnTo, http.StatusFound)

		return nil
	}
}

// Callback serves GET /auth/sso/:uid/callback.
func (h *Handler) Callback(writer http.ResponseWriter, req *http.Request) error {
	ctx, query := req.Context(), req.URL.Query()

	connectionUID, state := httpx.Param(req, paramConnectionUID), query.Get("state")
	binding := oauthstate.TakeSignInBinding(writer, req, state, h.svc.callbackURL(connectionUID))

	started, err := h.svc.finishFlow(ctx, connectionUID, state, binding)
	if err != nil {
		return auth.RedirectSignInError(writer, req, auth.PostLoginRedirect(ctx, "", ""), "",
			auth.OAuthCodeInvalidState, auth.OAuthDescInvalidState)
	}

	connection, org, err := h.svc.signInTarget(ctx, started.ConnectionUID)
	if err != nil {
		return auth.RedirectSignInError(writer, req, started.ReturnTo, started.OrgSlug, codeNotAvailable, descNotAvailable)
	}

	person, err := h.svc.finishAtProvider(ctx, connection, started, query)

	if started.TestUID != "" {
		h.svc.finishTest(ctx, org, connection, started, person, err)
		http.Redirect(writer, req, started.ReturnTo, http.StatusFound)

		return nil
	}

	if errors.Is(err, errCanceled) {
		return auth.RedirectSignInError(writer, req, started.ReturnTo, org.Slug, codeAccessDenied, descAccessDenied)
	}

	if err != nil {
		failure := idp.AsError(err)

		return h.refused(writer, req, started.ReturnTo, org.Slug,
			h.svc.refuse(ctx, connection, failure.Reason, failure.Detail, "", err))
	}

	signed, err := h.svc.signIn(ctx, org, connection, person, started.ReturnTo)
	if err != nil {
		var refused *SignInError
		if errors.As(err, &refused) {
			return h.refused(writer, req, started.ReturnTo, org.Slug, refused)
		}

		return auth.RedirectSignInError(writer, req, started.ReturnTo, org.Slug, codeNotAvailable, descNotAvailable)
	}

	if signed.link != "" {
		return askToConfirm(writer, req, signed.link)
	}

	return h.svc.Auth.FinishSSO(writer, req, started.ReturnTo, signed.outcome)
}

// refused sends the browser back to the sign-in page. The reason stays in the
// settings: this person may not be a member of the organization.
func (h *Handler) refused(
	writer http.ResponseWriter, req *http.Request, returnTo, orgSlug string, refused *SignInError,
) error {
	slog.DebugContext(req.Context(), "Single sign-on refused", "reference", refused.Reference)

	return auth.RedirectSignInError(writer, req, returnTo, orgSlug, codeRefused, refused.Reference)
}

// ownPath keeps the path of an address of this server, "" for any other one.
func (s *Service) ownPath(address string) string {
	target, err := url.Parse(address)
	if address == "" || err != nil {
		return ""
	}

	own, err := url.Parse(s.Config.Server.BaseURL)
	if err != nil || !strings.EqualFold(target.Host, own.Host) || target.Scheme != own.Scheme {
		return ""
	}

	return target.RequestURI()
}
