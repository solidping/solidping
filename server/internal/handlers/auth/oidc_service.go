package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/oauthstate"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

// Generic OIDC specific errors.
var (
	ErrOIDCNotConfigured = errors.New("generic OIDC provider is not configured")
	ErrOIDCDiscovery     = errors.New("oidc discovery failed")
	ErrOIDCTokenExchange = errors.New("oidc token exchange failed")
	ErrOIDCTokenInvalid  = errors.New("oidc id token validation failed")
)

const (
	oidcOAuthStatePrefix = "oauth_state:oidc:"
	oidcOAuthStateTTL    = 10 * time.Minute

	defaultConnectionName = "SSO"
)

// OIDCOAuthResult contains the result of a successful generic OIDC flow.
// It is the ProviderOutcome every federated callback hands to
// finishProviderCallback.
type OIDCOAuthResult = ProviderOutcome

// OIDCOAuthService signs people in with the OpenID Connect provider of the
// server: the connection without an organization (spec 2026-12-31-01), or what
// SP_OIDC_* says. The protocol is in internal/idp, shared with the connections
// of the organizations; the settings are served by internal/handlers/sso.
type OIDCOAuthService struct {
	db          db.Service
	cfg         *config.Config
	authService *Service
	providers   *idp.Client
}

// NewOIDCOAuthService creates a new generic OIDC service.
func NewOIDCOAuthService(dbService db.Service, cfg *config.Config, authService *Service) *OIDCOAuthService {
	return &OIDCOAuthService{
		db:          dbService,
		cfg:         cfg,
		authService: authService,
		providers:   idp.NewServerClient(),
	}
}

// ServerCallbackURL is the redirect URI of the provider of the server.
func ServerCallbackURL(baseURL string) string {
	return baseURL + "/api/v1/auth/oidc/callback"
}

// ServerProvider is the provider of the server, ready to sign somebody in. An
// address only counts when it says that it is verified: unlike the provider of
// an organization, it can open any account.
func ServerProvider(oidcCfg *config.OIDCOAuthConfig, baseURL string) *idp.Provider {
	settings := systemconfig.OIDCSettings(oidcCfg)
	settings.Issuer = strings.TrimSpace(settings.Issuer)

	return &idp.Provider{
		Settings: settings, ClientSecret: oidcCfg.ClientSecret,
		RedirectURL:        ServerCallbackURL(baseURL),
		NeedsVerifiedEmail: true, NeedsGroups: groupMappingConfigured(oidcCfg),
	}
}

func (s *OIDCOAuthService) provider() (*idp.Provider, error) {
	// One snapshot for the whole request (spec 2026-11-25-02).
	oidcCfg := s.cfg.SSO().OIDC
	if !oidcCfg.Configured() {
		return nil, ErrOIDCNotConfigured
	}

	return ServerProvider(&oidcCfg, s.cfg.Server.BaseURL), nil
}

// startLogin returns the address that signs somebody in at the provider, and
// what ties the sign-in to their browser.
func (s *OIDCOAuthService) startLogin(
	ctx context.Context, redirectURI, orgSlug string,
) (string, *oauthstate.SignInBinding, error) {
	provider, err := s.provider()
	if err != nil {
		return "", nil, err
	}

	flow := idp.NewFlow()

	target, err := s.providers.AuthorizeURL(ctx, provider, flow, "")
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrOIDCDiscovery, err)
	}

	binding, err := s.storeOAuthState(ctx, flow, redirectURI, orgSlug)

	return target, binding, err
}

// storeOAuthState keeps what the callback needs to finish the flow, and returns
// what the browser has to keep.
func (s *OIDCOAuthService) storeOAuthState(
	ctx context.Context, flow *idp.Flow, redirectURI, orgSlug string,
) (*oauthstate.SignInBinding, error) {
	binding, bindingHash, err := oauthstate.NewSignInBinding(flow.State, ServerCallbackURL(s.cfg.Server.BaseURL))
	if err != nil {
		return nil, err
	}

	stateJSON, err := json.Marshal(OAuthState{
		Nonce:       flow.State,
		RedirectURI: redirectURI,
		OrgSlug:     orgSlug,
		CreatedAt:   time.Now().Unix(),
		TokenNonce:  flow.Nonce,
		Verifier:    flow.Verifier,
		BindingHash: bindingHash,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal state: %w", err)
	}

	stateValue := &models.JSONMap{keyState: string(stateJSON)}
	ttl := oidcOAuthStateTTL

	if err := s.db.SetStateEntry(ctx, nil, oidcOAuthStatePrefix+flow.State, stateValue, &ttl); err != nil {
		return nil, fmt.Errorf("failed to store state: %w", err)
	}

	return binding, nil
}

// ValidateOAuthState validates and consumes an OAuth state. binding is what the
// browser kept: another browser than the one that started the sign-in gets the
// answer of an unknown state, and does not use it up.
func (s *OIDCOAuthService) ValidateOAuthState(ctx context.Context, stateParam, binding string) (*OAuthState, error) {
	entry, err := s.db.GetStateEntry(ctx, nil, oidcOAuthStatePrefix+stateParam)
	if err != nil || entry == nil {
		return nil, ErrInvalidOAuthState
	}

	state, usable := decodeOIDCState(entry)
	if usable && !oauthstate.BindingMatches(state.BindingHash, binding) {
		return nil, ErrInvalidOAuthState
	}

	// Delete state (one-time use)
	live, err := s.db.DeleteStateEntry(ctx, nil, oidcOAuthStatePrefix+stateParam)
	if err != nil || !live || !usable {
		return nil, ErrInvalidOAuthState
	}

	return state, nil
}

// decodeOIDCState reads a stored state, and reports whether it can still finish
// a sign-in.
func decodeOIDCState(entry *models.StateEntry) (*OAuthState, bool) {
	if entry.Value == nil {
		return nil, false
	}

	stateJSON, _ := (*entry.Value)[keyState].(string)

	var state OAuthState
	if err := json.Unmarshal([]byte(stateJSON), &state); err != nil {
		return nil, false
	}

	return &state, time.Now().Unix()-state.CreatedAt <= int64(oidcOAuthStateTTL.Seconds())
}

// HandleCallback finishes a sign-in: it trades the code for the person who
// signed in at the provider, whose ID token is checked by idp.Client, and
// opens or creates their account.
func (s *OIDCOAuthService) HandleCallback(
	ctx context.Context, code string, state *OAuthState,
) (*OIDCOAuthResult, error) {
	provider, err := s.provider()
	if err != nil {
		return nil, err
	}

	connection, err := s.connection(ctx)
	if err != nil {
		return nil, err
	}

	person, err := s.providers.Finish(ctx, provider,
		&idp.Flow{State: state.Nonce, Nonce: state.TokenNonce, Verifier: state.Verifier}, code)
	if err != nil {
		failure := idp.AsError(err)
		refusal := idp.Refusal{Reason: failure.Reason, Detail: failure.Detail, Cause: err}
		refusal.Record(ctx, s.db, connection)

		return nil, oidcFailure(failure)
	}

	if reason := CheckServerPerson(person); reason != "" {
		refusal := idp.Refusal{Reason: reason, Email: person.Email}
		refusal.Record(ctx, s.db, connection)

		return nil, ErrEmailNotVerified
	}

	// Look up organization by slug
	org, err := s.db.GetOrganizationBySlug(ctx, state.OrgSlug)
	if err != nil {
		return nil, fmt.Errorf("organization not found: %w", err)
	}

	user, err := s.openAccount(ctx, connection, person)
	if err != nil {
		return nil, fmt.Errorf("failed to find/create user: %w", err)
	}

	// IdP group → role mapping (spec 2026-11-21-02). The groups come from the
	// verified ID token, merged with the userinfo response of the same token
	// exchange; never from the request or the state.
	roleChanges, syncErr := s.syncGroupRoles(ctx, user, org, person.Groups)
	if syncErr != nil {
		return nil, syncErr
	}

	// Admission policy + session minting, shared by every connector
	// (see Service.JoinOrgViaLogin). A user the org does not admit gets
	// login.Pending instead of a membership, with a session on an org they
	// already belong to (login.FallbackOrgSlug) or an org-less one.
	login, err := s.authService.CompleteOrgLogin(ctx, org, user, s.loginOptions()...)
	if err != nil {
		return nil, err
	}

	outcome := login.Outcome(org.Slug, user.UID)
	outcome.RoleChanges = roleChanges

	return outcome, nil
}

// oidcFailure is the error the sign-in page explains.
func oidcFailure(failure *idp.Error) error {
	if failure.Reason == idp.ReasonTokenInvalid {
		return fmt.Errorf("%w: %w", ErrOIDCTokenInvalid, failure)
	}

	return fmt.Errorf("%w: %w", ErrOIDCTokenExchange, failure)
}

// CheckServerPerson says why somebody the provider of the server signed in is
// refused, "" when they are not. The address is never taken as verified for
// want of an answer: anybody could name the address of an existing account.
func CheckServerPerson(person *idp.Person) idp.Reason {
	address, err := normalizeEmail(person.Email)
	if err != nil {
		return idp.ReasonEmailMissing
	}

	person.Email = address

	if person.EmailCheck != idp.EmailVerified {
		return idp.ReasonEmailNotVerified
	}

	return ""
}

// recordProviderError keeps the error a person came back with.
func (s *OIDCOAuthService) recordProviderError(ctx context.Context, failure *idp.Error) {
	connection, err := s.connection(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Failed to record a refused sign-in", "error", err)

		return
	}

	refusal := idp.Refusal{Reason: failure.Reason, Detail: failure.Detail}
	refusal.Record(ctx, s.db, connection)
}

// connection is the row the accounts are linked to. A provider set up by the
// environment alone gets one at the first sign-in.
func (s *OIDCOAuthService) connection(ctx context.Context) (*models.SSOConnection, error) {
	return ServerConnection(ctx, s.db, s.cfg)
}

// ServerConnection returns the connection of the server, and creates it when
// there is none.
func ServerConnection(ctx context.Context, store db.Service, cfg *config.Config) (*models.SSOConnection, error) {
	connection, err := store.GetSSOConnection(ctx, "")
	if errors.Is(err, sql.ErrNoRows) {
		name := strings.TrimSpace(cfg.SSO().OIDC.DisplayName)
		if name == "" {
			name = defaultConnectionName
		}

		connection, err = store.EnsureServerSSOConnection(ctx, models.NewSSOConnection("", name))
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get the connection of the server: %w", err)
	}

	return connection, nil
}

// ServerAccount is what a sign-in with the provider of the server opens.
type ServerAccount struct {
	// User is nil when the account has to be created.
	User *models.User
	// Identity is the link of the person, nil when there is none.
	Identity *models.SSOIdentity
	// Stale is a link that has to go first.
	Stale *models.SSOIdentity
}

// FindServerAccount looks for the account of a person: the one they are linked
// to, or else the one that has their verified address.
func FindServerAccount(
	ctx context.Context, store db.Service, connectionUID, subject, address string,
) (*ServerAccount, error) {
	found := &ServerAccount{}

	identity, err := store.GetSSOIdentity(ctx, connectionUID, subject)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to get the identity: %w", err)
	}

	if err == nil {
		user, userErr := store.GetUser(ctx, identity.UserUID)
		if userErr == nil {
			found.User, found.Identity = user, identity

			return found, nil
		}

		if !errors.Is(userErr, sql.ErrNoRows) {
			return nil, fmt.Errorf("failed to get user behind the identity: %w", userErr)
		}

		// The account was deleted: the person starts again.
		found.Stale = identity
	}

	user, err := store.GetUserByEmail(ctx, address)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user == nil) {
		return found, nil
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}

	found.User = user

	links, err := store.ListSSOIdentitiesByUsers(ctx, []string{user.UID})
	if err != nil {
		return nil, fmt.Errorf("failed to list the identities: %w", err)
	}

	// The provider vouches for the address, so the account follows it to the
	// subject that has it now.
	for _, link := range links {
		if link.ConnectionUID == connectionUID {
			found.Stale = link
		}
	}

	return found, nil
}

// openAccount returns the account of a person, created or linked if needed.
func (s *OIDCOAuthService) openAccount(
	ctx context.Context, connection *models.SSOConnection, person *idp.Person,
) (*models.User, error) {
	found, err := FindServerAccount(ctx, s.db, connection.UID, person.Subject, person.Email)
	if err != nil {
		return nil, err
	}

	if found.Identity != nil {
		found.Identity.Email, found.Identity.LastSignInAt = person.Email, time.Now()
		if err = s.db.SaveSSOIdentity(ctx, found.Identity); err != nil {
			return nil, fmt.Errorf("failed to update the identity: %w", err)
		}

		return found.User, nil
	}

	if found.Stale != nil {
		if err = s.db.DeleteSSOIdentities(ctx, connection.UID, found.Stale.UserUID); err != nil {
			return nil, fmt.Errorf("failed to clear the old identity: %w", err)
		}
	}

	user := found.User
	if user == nil {
		if user, err = s.authService.CreateSSOUser(ctx, connection, person.Email, person.Name, person.AvatarURL); err != nil {
			return nil, err
		}
	}

	identity := models.NewSSOIdentity(connection.UID, user.UID, person.Subject, person.Email)
	if err = s.db.SaveSSOIdentity(ctx, identity); err != nil {
		return nil, fmt.Errorf("failed to create the identity: %w", err)
	}

	return user, nil
}
