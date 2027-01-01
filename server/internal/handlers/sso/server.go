package sso

import (
	"context"
	"log/slog"
	"net/url"
	"slices"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

// The connection of the server is the one without an organization. It goes
// through the same steps as the others: a draft, a test, an activation. What
// changes is here: SP_OIDC_* and the configuration file have their say, its
// provider can be on a private network, and it opens any account whose address
// it verified. The sign-in itself is auth.OIDCOAuthService.

// serverScope stands for the server where the slug of an organization is
// expected. No slug has a star.
const serverScope = "*"

func isServer(org *models.Organization) bool { return org.UID == "" }

func (s *Service) client(server bool) *idp.Client {
	if server {
		return s.ServerProviders
	}

	return s.Providers
}

func serverSettingsPage(orgSlug string) string {
	return config.DashboardBasePath + "/orgs/" + url.PathEscape(orgSlug) + "/server/identity-provider"
}

func (s *Service) serverActive() bool {
	oidc := s.Config.SSO().OIDC

	return oidc.Configured()
}

// liveSettings are the settings people sign in with, nil when they cannot.
func (s *Service) liveSettings(connection *models.SSOConnection) *models.SSOSettings {
	if connection.OrgUID() != "" {
		if !connection.Active() {
			return nil
		}

		return connection.Settings
	}

	oidc := s.Config.SSO().OIDC
	if !oidc.Configured() {
		return nil
	}

	settings := systemconfig.OIDCSettings(&oidc)
	if connection.Settings != nil {
		settings.SecretExpiresOn = connection.Settings.SecretExpiresOn

		if sameIssuer(settings.Issuer, connection.Settings.Issuer) {
			settings.Preset = connection.Settings.Preset
		}
	}

	return settings
}

// describeServer replaces what is stored by what is in use.
func (s *Service) describeServer(connection *models.SSOConnection, resp *ConnectionResponse) {
	resp.Settings = s.liveSettings(connection)
	resp.Active = resp.Settings != nil
	resp.JoinRole, resp.JoinMode, resp.ProviderTwoFactor, resp.LoginURI = "", "", nil, ""
	resp.RedirectURI = auth.ServerCallbackURL(s.Config.Server.BaseURL)
	resp.Environment = systemconfig.ApplyOIDCEnvironment(&config.OIDCOAuthConfig{})

	if slices.Contains(resp.Environment, fieldName) {
		resp.Name = s.Config.SSO().OIDC.DisplayName
	}
}

// serverConfig is what the sign-in reads of settings.
func serverConfig(settings *models.SSOSettings) *config.OIDCOAuthConfig {
	oidc := systemconfig.OIDCConfig("", settings, "")

	return &oidc
}

// withEnvironment writes in settings what SP_OIDC_* decides.
func withEnvironment(settings *models.SSOSettings) *models.SSOSettings {
	oidc := serverConfig(settings)
	systemconfig.ApplyOIDCEnvironment(oidc)

	decided := systemconfig.OIDCSettings(oidc)
	decided.Preset, decided.SecretExpiresOn = settings.Preset, settings.SecretExpiresOn

	return decided
}

// hasOutsideSecret reports whether the environment has the client secret, or
// the configuration file the one of this application.
func (s *Service) hasOutsideSecret(settings *models.SSOSettings) bool {
	if slices.Contains(systemconfig.ApplyOIDCEnvironment(&config.OIDCOAuthConfig{}), fieldClientSecret) {
		return true
	}

	outside := systemconfig.OIDCOutsideConnection(s.Config)

	return outside.ClientSecret != "" && sameApplication(systemconfig.OIDCSettings(&outside), settings)
}

func (s *Service) serverProvider(
	ctx context.Context, connection *models.SSOConnection, draft bool,
) (*idp.Provider, error) {
	if !draft {
		oidc := s.Config.SSO().OIDC
		if !oidc.Configured() {
			return nil, ErrNoConnection
		}

		return auth.ServerProvider(&oidc, s.Config.Server.BaseURL), nil
	}

	secret, err := s.draftSecretOfServer(ctx, connection)
	if err != nil {
		return nil, err
	}

	oidc := systemconfig.OIDCConfig(connection.Name, connection.DraftSettings, secret)
	systemconfig.ApplyOIDCEnvironment(&oidc)

	return auth.ServerProvider(&oidc, s.Config.Server.BaseURL), nil
}

// draftSecretOfServer is the secret entered with the draft, or else the one in
// use when the application is the same.
func (s *Service) draftSecretOfServer(ctx context.Context, connection *models.SSOConnection) (string, error) {
	switch {
	case connection.DraftClientSecret != nil:
		return s.Secrets.Open(ctx, "", *connection.DraftClientSecret)
	case connection.ClientSecret != nil && sameApplication(connection.Settings, connection.DraftSettings):
		return s.Secrets.Open(ctx, "", *connection.ClientSecret)
	default:
		return systemconfig.OIDCOutsideConnection(s.Config).ClientSecret, nil
	}
}

// refreshServer makes this instance use the settings at once. The others do
// within config.SSOConfigRefreshTTL.
func (s *Service) refreshServer(ctx context.Context) {
	if err := systemconfig.RefreshSSOConfig(ctx, s.DB, s.Config); err != nil {
		slog.ErrorContext(ctx, "Failed to refresh the sign-in providers", "error", err)
	}
}

// dropParameters forgets the auth.oidc.* parameters the connection replaced.
// They would bring a deleted provider back at the next start.
func (s *Service) dropParameters(ctx context.Context) {
	if err := systemconfig.DropOIDCParameters(ctx, s.DB); err != nil {
		slog.ErrorContext(ctx, "Failed to delete the old OpenID Connect parameters", "error", err)
	}
}

func checkServerUpdate(req *UpdateConnectionRequest) error {
	if req.ProviderTwoFactor != nil {
		return &FieldError{"providerTwoFactor", "NOT_SUPPORTED", "each organization decides what its provider stands for"}
	}

	if req.JoinRole != nil || req.JoinMode != nil {
		return &FieldError{fieldJoinMode, "NOT_SUPPORTED", "each organization decides who joins it"}
	}

	if req.Name != nil &&
		slices.Contains(systemconfig.ApplyOIDCEnvironment(&config.OIDCOAuthConfig{}), fieldName) {
		return &FieldError{fieldName, "SET_BY_ENVIRONMENT", "SP_OIDC_DISPLAY_NAME decides the name"}
	}

	return nil
}

// serverTest returns the test sign-in a callback of the server answers.
func (s *Service) serverTest(ctx context.Context, state, binding string) (*models.SSOConnection, *flow, error) {
	connection, err := s.connection(ctx, "")
	if err != nil {
		return nil, nil, err
	}

	if connection == nil {
		return nil, nil, ErrNoConnection
	}

	started, err := s.finishFlow(ctx, connection.UID, state, binding)

	return connection, started, err
}

// decideForServer is decide for the server, as auth.OIDCOAuthService does it.
func (s *Service) decideForServer(
	ctx context.Context, _ *models.Organization, connection *models.SSOConnection,
	settings *models.SSOSettings, person *idp.Person,
) (*decision, *refusal, error) {
	if reason := auth.CheckServerPerson(person); reason != "" {
		return nil, &refusal{Reason: reason}, nil
	}

	// The links do not survive a change of application: look by address alone.
	linkedTo := connection.UID
	if live := s.liveSettings(connection); live != nil && !sameApplication(live, settings) {
		linkedTo = ""
	}

	found, err := auth.FindServerAccount(ctx, s.DB, linkedTo, person.Subject, person.Email)
	if err != nil {
		return nil, nil, err
	}

	return &decision{user: found.User, identity: found.Identity, stale: found.Stale}, nil, nil
}
