package sso

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// The people from outside the domains of the organization, such as a contractor
// (spec 2026-12-31-01, section 3). The provider of the organization can assert
// any address, so it never opens their account on its own: an invitation made
// them a member, which proved their address, and they confirm the link from a
// session of their own. The session it then opens is limited to the
// organization (auth.SessionLimitGate).

const (
	linkPrefix = "sso_link:"
	linkTTL    = 15 * time.Minute

	// linkCookie holds the token of the link to confirm. In a cookie rather than
	// in the address of the page, so that the address confirms nothing. Callback
	// sets it, and only answers the browser that started the sign-in
	// (flow.BindingHash): nobody gets somebody else to link the wrong person by
	// having them open a callback.
	linkCookie     = "sp_sso_link"
	linkCookiePath = auth.PathSSOLink

	linkPage = config.DashboardBasePath + "/sso-link"
)

var (
	// ErrNoLink means that this browser has no link to confirm, or not any more.
	ErrNoLink = errors.New("there is no sign-in to confirm, or it took too long")

	errOtherAccount = errors.New("this link is for another account")
)

// findOutside looks for the member whose address is outside the domains of the
// organization.
func (s *Service) findOutside(
	ctx context.Context, org *models.Organization, person *idp.Person, decided *decision,
) (*refusal, error) {
	user, err := s.DB.GetUserByEmail(ctx, person.Email)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user == nil) {
		return outsideDomains(person), nil
	}

	if err != nil {
		return nil, fmt.Errorf("get user by email: %w", err)
	}

	refused, err := s.checkOutside(ctx, org, user, person)
	if refused != nil || err != nil {
		return refused, err
	}

	decided.user, decided.confirm = user, true

	return nil, nil //nolint:nilnil // nothing to refuse
}

// checkOutside refuses an account outside the domains of the organization that
// its provider cannot open. The membership comes first: the answer must not tell
// anything about the account of somebody else.
func (s *Service) checkOutside(
	ctx context.Context, org *models.Organization, user *models.User, person *idp.Person,
) (*refusal, error) {
	member, err := s.DB.GetMemberByUserAndOrg(ctx, user.UID, org.UID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && member == nil) {
		return outsideDomains(person), nil
	}

	if err != nil {
		return nil, fmt.Errorf("get the member: %w", err)
	}

	if refused := protected(user); refused != nil {
		return refused, nil
	}

	err = auth.RefuseManagedAddress(ctx, s.DB, user.Email)
	if _, managed := errors.AsType[*auth.ManagedError](err); managed {
		return &refusal{Reason: ReasonManagedElsewhere, Detail: auth.MailDomain(user.Email), account: true}, nil
	}

	return nil, err
}

// pendingLink is a sign-in that waits for the holder of the account.
type pendingLink struct {
	ConnectionUID string     `json:"connectionUid"`
	UserUID       string     `json:"userUid"`
	Person        idp.Person `json:"person"`
	ReturnTo      string     `json:"returnTo"`
}

// askConfirmation keeps a sign-in until the holder of the account confirms the
// link, and returns its token.
func (s *Service) askConfirmation(
	ctx context.Context, connection *models.SSOConnection, person *idp.Person, user *models.User, returnTo string,
) (string, error) {
	link := pendingLink{ConnectionUID: connection.UID, UserUID: user.UID, Person: *person, ReturnTo: returnTo}
	link.Person.Claims, link.Person.Groups = nil, nil

	token := idp.NewFlow().State
	if err := s.putState(ctx, linkPrefix+token, &link, linkTTL); err != nil {
		return "", fmt.Errorf("keep the link to confirm: %w", err)
	}

	return token, nil
}

func (s *Service) pendingLink(
	ctx context.Context, token string,
) (*pendingLink, *models.SSOConnection, *models.Organization, error) {
	var link pendingLink
	if token == "" || !s.getState(ctx, linkPrefix+token, &link) {
		return nil, nil, nil, ErrNoLink
	}

	connection, org, err := s.signInTarget(ctx, link.ConnectionUID)
	if err != nil || !connection.Active() {
		return nil, nil, nil, ErrNoLink
	}

	return &link, connection, org, nil
}

// LinkOrganization is the organization of a link to confirm.
type LinkOrganization struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// LinkResponse is a link to confirm.
type LinkResponse struct {
	Organization LinkOrganization `json:"organization"`
	// Provider is the name of the connection.
	Provider string `json:"provider"`
	// Email is the address of the account.
	Email string `json:"email"`
}

// PendingLink returns the link that a browser has to confirm.
func (s *Service) PendingLink(ctx context.Context, token string) (*LinkResponse, error) {
	link, connection, org, err := s.pendingLink(ctx, token)
	if err != nil {
		return nil, err
	}

	return &LinkResponse{
		Organization: LinkOrganization{Slug: org.Slug, Name: org.DisplayName()},
		Provider:     connection.Name, Email: link.Person.Email,
	}, nil
}

// LinkConfirmation is the session of the connection, and where to go with it.
type LinkConfirmation struct {
	auth.HandoffExchangeResponse

	// ContinueURL is set instead of a session when a mobile app asked for the
	// sign-in: it goes through the provider again, and ends in the app.
	ContinueURL string `json:"continueUrl,omitempty"`
}

// ConfirmLink links the account of the caller to the person who signed in at
// the provider, and signs them in with the connection.
func (s *Service) ConfirmLink(
	ctx context.Context, token string, caller *auth.Claims, authContext auth.Context,
) (*LinkConfirmation, error) {
	link, connection, org, err := s.pendingLink(ctx, token)
	if err != nil {
		return nil, err
	}

	if !caller.IsSession() || caller.UserUID != link.UserUID {
		return nil, errOtherAccount
	}

	if live, deleteErr := s.DB.DeleteStateEntry(ctx, nil, linkPrefix+token); deleteErr != nil || !live {
		return nil, ErrNoLink
	}

	if err = s.confirm(ctx, org, connection, link); err != nil {
		return nil, err
	}

	if auth.IsAppSignIn(link.ReturnTo) {
		return &LinkConfirmation{
			ContinueURL: auth.ConnectionLoginPath(connection.UID) + "?redirect_uri=" + url.QueryEscape(link.ReturnTo),
		}, nil
	}

	session, err := s.Auth.OpenLinkedSession(ctx, caller, org, connection, authContext)
	if err != nil {
		return nil, s.refuse(ctx, connection, idp.ReasonInternal, "", link.Person.Email, err)
	}

	return &LinkConfirmation{
		HandoffExchangeResponse: auth.HandoffExchangeResponse{LoginResponse: *session, ReturnTo: link.ReturnTo},
	}, nil
}

// confirm decides again: the organization may have changed since the sign-in.
func (s *Service) confirm(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection, link *pendingLink,
) error {
	defer s.lock("sign-in:" + org.UID)()

	person := &link.Person

	decided, refused, err := s.decide(ctx, org, connection, connection.Settings, person)
	if err != nil {
		return s.refuse(ctx, connection, idp.ReasonInternal, "", person.Email, err)
	}

	if refused != nil {
		return s.refuse(ctx, connection, refused.Reason, refused.Detail, person.Email, nil)
	}

	if decided.user == nil || decided.user.UID != link.UserUID {
		return ErrNoLink
	}

	if !decided.confirm {
		_, err = s.apply(ctx, org, connection, person, decided)
	} else {
		err = s.linkConfirmed(ctx, org, connection, person, decided)
	}

	if err != nil {
		return s.refuse(ctx, connection, idp.ReasonInternal, "", person.Email, err)
	}

	return nil
}

// linkConfirmed links an account to a person its holder vouches for, in place
// of the person it was linked to.
func (s *Service) linkConfirmed(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection,
	person *idp.Person, decided *decision,
) error {
	if err := s.dropStale(ctx, connection, decided); err != nil {
		return err
	}

	user, now := decided.user, time.Now()

	if err := s.DB.DeleteSSOIdentities(ctx, connection.UID, user.UID); err != nil {
		return fmt.Errorf("drop the previous link: %w", err)
	}

	identity := models.NewSSOIdentity(connection.UID, user.UID, person.Subject, person.Email)
	identity.ConfirmedAt = &now

	if err := s.DB.SaveSSOIdentity(ctx, identity); err != nil {
		return fmt.Errorf("link the account: %w", err)
	}

	s.auditAccount(ctx, org.UID, models.EventTypeOrgSSOAccountLinked, user, models.JSONMap{
		auditKeyEmail: user.Email, "created": false, "cleaned": false, "confirmed": true,
	})

	return nil
}

func setLinkCookie(writer http.ResponseWriter, req *http.Request, token string, maxAge time.Duration) {
	seconds := int(maxAge.Seconds())
	if token == "" {
		seconds = -1
	}

	http.SetCookie(writer, &http.Cookie{
		Name: linkCookie, Value: token, Path: linkCookiePath, MaxAge: seconds,
		HttpOnly: true, Secure: httpx.IsTLS(req), SameSite: http.SameSiteLaxMode,
	})
}

func linkToken(req *http.Request) string {
	cookie, err := req.Cookie(linkCookie)
	if err != nil {
		return ""
	}

	return cookie.Value
}

// askToConfirm sends the browser to the page that asks to confirm the link.
func askToConfirm(writer http.ResponseWriter, req *http.Request, token string) error {
	setLinkCookie(writer, req, token, linkTTL)
	http.Redirect(writer, req, linkPage, http.StatusFound)

	return nil
}

// GetLink serves GET /auth/sso/link: what this browser has to confirm.
func (h *Handler) GetLink(writer http.ResponseWriter, req *http.Request) error {
	link, err := h.svc.PendingLink(req.Context(), linkToken(req))

	return h.answer(writer, req, http.StatusOK, link, err)
}

// ConfirmLink serves POST /auth/sso/link.
func (h *Handler) ConfirmLink(writer http.ResponseWriter, req *http.Request) error {
	caller, _ := req.Context().Value(base.ContextKeyClaims).(*auth.Claims)

	confirmed, err := h.svc.ConfirmLink(req.Context(), linkToken(req), caller, auth.Context{
		UserAgent: req.Header.Get("User-Agent"), RemoteAddr: base.ExtractRemoteAddr(req),
	})

	var refused *SignInError

	switch {
	case errors.As(err, &refused):
		return h.WriteError(writer, http.StatusForbidden, codeRefused, refused.Reference)
	case errors.Is(err, errOtherAccount):
		return h.WriteErrorErr(writer, req, http.StatusForbidden, base.ErrorCodeForbidden, err.Error(), err)
	case err != nil:
		return h.fail(writer, req, err)
	}

	setLinkCookie(writer, req, "", 0)

	if confirmed.AccessToken != "" {
		auth.SetSessionCookie(writer, req, &confirmed.LoginResponse)
	}

	return h.WriteJSON(writer, http.StatusOK, confirmed)
}
