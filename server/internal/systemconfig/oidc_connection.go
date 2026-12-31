package systemconfig

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"strings"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sysparamseal"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// The OpenID Connect provider of the server is a connection like the one of an
// organization, without the organization (spec 2026-12-31-01). The auth.oidc.*
// parameters described it before: they are read once, to make that connection.
// SP_OIDC_* still wins over it.

const (
	oidcParameterPrefix = "auth.oidc."
	defaultOIDCName     = "SSO"
)

// oidcSettingNames names, as in models.SSOSettings, what a parameter sets.
//
//nolint:gochecknoglobals // constant map
var oidcSettingNames = map[ParameterKey]string{
	KeyOIDCEnabled: "enabled", KeyOIDCDisplayName: "name", KeyOIDCIssuerURL: "issuer",
	KeyOIDCClientID: "clientId", KeyOIDCClientSecret: "clientSecret", KeyOIDCScopes: "scopes",
	KeyOIDCEmailClaim: "emailClaim", KeyOIDCNameClaim: "nameClaim", KeyOIDCAvatarClaim: "avatarClaim",
	KeyOIDCGroupsClaim: "groupsClaim", KeyOIDCSuperAdminGroups: "superAdminGroups",
	KeyOIDCOrgAdminGroups: "orgAdminGroups",
}

// IsOIDCParameterKey reports whether key described the OpenID Connect provider
// of the server before it was a connection.
func IsOIDCParameterKey(key string) bool {
	return strings.HasPrefix(key, oidcParameterPrefix)
}

// OIDCConfig is what the sign-in reads of a connection.
func OIDCConfig(name string, settings *models.SSOSettings, secret string) config.OIDCOAuthConfig {
	return config.OIDCOAuthConfig{
		Enabled: true, DisplayName: name,
		IssuerURL: settings.Issuer, ClientID: settings.ClientID, ClientSecret: secret, Scopes: settings.Scopes,
		EmailClaim: settings.EmailClaim, NameClaim: settings.NameClaim, AvatarClaim: settings.AvatarClaim,
		GroupsClaim: settings.GroupsClaim, SuperAdminGroups: settings.SuperAdminGroups,
		OrgAdminGroups: settings.OrgAdminGroups,
	}
}

// OIDCSettings is the opposite of OIDCConfig.
func OIDCSettings(oidc *config.OIDCOAuthConfig) *models.SSOSettings {
	return &models.SSOSettings{
		Preset: oidcPreset(oidc.IssuerURL),
		Issuer: oidc.IssuerURL, ClientID: oidc.ClientID, Scopes: oidc.Scopes,
		EmailClaim: oidc.EmailClaim, NameClaim: oidc.NameClaim, AvatarClaim: oidc.AvatarClaim,
		GroupsClaim: oidc.GroupsClaim, SuperAdminGroups: oidc.SuperAdminGroups, OrgAdminGroups: oidc.OrgAdminGroups,
	}
}

// oidcPreset guesses the provider behind an issuer: it only decides which help
// the dashboard shows.
func oidcPreset(issuer string) string {
	parsed, err := url.Parse(issuer)
	if err != nil {
		return "other"
	}

	host := strings.ToLower(parsed.Hostname())

	switch {
	case host == "accounts.google.com":
		return "google"
	case host == "login.microsoftonline.com":
		return "entra"
	case strings.HasSuffix(host, ".okta.com"):
		return "okta"
	case strings.Contains(parsed.Path, "/realms/"):
		return "keycloak"
	default:
		return "other"
	}
}

// ApplyOIDCEnvironment overlays SP_OIDC_* on oidc, and returns the names of the
// settings it decides.
func ApplyOIDCEnvironment(oidc *config.OIDCOAuthConfig) []string {
	decided := []string{}
	scratch := &config.Config{OIDC: *oidc}

	known := getKnownParameters()
	for i := range known {
		def := &known[i]
		if value := os.Getenv(def.EnvVar); value != "" && IsOIDCParameterKey(string(def.Key)) {
			def.ApplyFunc(scratch, value)

			decided = append(decided, oidcSettingNames[def.Key])
		}
	}

	*oidc = scratch.OIDC

	return decided
}

// OIDCOutsideConnection is the provider the environment and the configuration
// file describe on their own.
func OIDCOutsideConnection(cfg *config.Config) config.OIDCOAuthConfig {
	oidc := cfg.SSOBase().OIDC
	ApplyOIDCEnvironment(&oidc)

	return oidc
}

func applyOIDCParameters(params map[string]any, oidc *config.OIDCOAuthConfig) {
	scratch := &config.Config{OIDC: *oidc}

	known := getKnownParameters()
	for i := range known {
		def := &known[i]
		if value, ok := params[string(def.Key)]; ok && IsOIDCParameterKey(string(def.Key)) {
			def.ApplyFunc(scratch, value)
		}
	}

	*oidc = scratch.OIDC
}

func parameterValues(params []*models.Parameter) map[string]any {
	values := make(map[string]any, len(params))

	for _, param := range params {
		if value, ok := param.Value["value"]; ok {
			values[param.Key] = value
		}
	}

	return values
}

// serverSecrets seals the client secret of the provider of the server with the
// key of the system, which the store carries.
func serverSecrets(store any) idp.Secrets {
	sealed, ok := store.(interface{ Sealer() sysparamseal.Sealer })
	if !ok || sealed.Sealer() == nil {
		return idp.Secrets{}
	}

	return idp.Secrets{System: sealed.Sealer()}
}

// overlayServerConnection writes the connection of the server in oidc, and
// takes out of params what it replaces.
func overlayServerConnection(
	ctx context.Context, store any, params map[string]any, oidc *config.OIDCOAuthConfig,
) error {
	connections, ok := store.(interface {
		GetSSOConnection(ctx context.Context, orgUID string) (*models.SSOConnection, error)
	})
	if !ok {
		return nil
	}

	connection, err := connections.GetSSOConnection(ctx, "")
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("get the OpenID Connect provider of the server: %w", err)
	}

	if connection.Settings == nil {
		oidc.DisplayName = connection.Name

		delete(params, string(KeyOIDCDisplayName))

		return nil
	}

	// Without a secret of its own, it uses the one of the configuration.
	secret := oidc.ClientSecret

	if connection.ClientSecret != nil {
		if secret, err = serverSecrets(store).Open(ctx, "", *connection.ClientSecret); err != nil {
			return fmt.Errorf("OpenID Connect provider of the server: %w", err)
		}
	}

	*oidc = OIDCConfig(connection.Name, connection.Settings, secret)

	maps.DeleteFunc(params, func(key string, _ any) bool { return IsOIDCParameterKey(key) })

	return nil
}

// AdoptOIDCParameters makes the connection of the server from the auth.oidc.*
// parameters, once. A provider that could sign people in still can, and the
// accounts keep their links. The parameters stay for the instances that still
// run the previous version: nothing reads them once there is a connection.
//
// It runs before the parameters are applied to cfg.
func AdoptOIDCParameters(ctx context.Context, store db.Service, cfg *config.Config) error {
	connection, err := store.GetSSOConnection(ctx, "")
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get the OpenID Connect provider of the server: %w", err)
	}

	if err == nil && (connection.Settings != nil || connection.DraftSettings != nil) {
		return nil
	}

	list, err := store.ListSystemParameters(ctx)
	if err != nil {
		return fmt.Errorf("failed to load system parameters: %w", err)
	}

	candidate, err := connectionFromParameters(ctx, store, cfg, parameterValues(list))
	if err != nil || candidate == nil {
		return err
	}

	kept, err := store.EnsureServerSSOConnection(ctx, candidate)
	if err != nil {
		return fmt.Errorf("save the OpenID Connect provider of the server: %w", err)
	}

	if kept.UID != candidate.UID && kept.Settings == nil && kept.DraftSettings == nil {
		candidate.UID = kept.UID
		if err = store.SaveSSOConnection(ctx, candidate); err != nil {
			return fmt.Errorf("save the OpenID Connect provider of the server: %w", err)
		}
	}

	slog.InfoContext(ctx, "The OpenID Connect provider of the server is now a connection",
		"issuer", OIDCConfig("", orEmpty(candidate.Settings, candidate.DraftSettings), "").IssuerURL,
		"inUse", candidate.Settings != nil)

	return nil
}

func orEmpty(options ...*models.SSOSettings) *models.SSOSettings {
	for _, settings := range options {
		if settings != nil {
			return settings
		}
	}

	return &models.SSOSettings{}
}

// connectionFromParameters returns nil when there is nothing to keep.
func connectionFromParameters(
	ctx context.Context, store any, cfg *config.Config, params map[string]any,
) (*models.SSOConnection, error) {
	var stored config.OIDCOAuthConfig

	applyOIDCParameters(params, &stored)

	alone := stored
	alone.Enabled, alone.DisplayName = false, ""

	if alone == (config.OIDCOAuthConfig{}) {
		return nil, nil //nolint:nilnil // nothing to keep
	}

	effective := cfg.SSOBase().OIDC
	applyOIDCParameters(params, &effective)
	ApplyOIDCEnvironment(&effective)

	name := strings.TrimSpace(effective.DisplayName)
	if name == "" {
		name = defaultOIDCName
	}

	connection := models.NewSSOConnection("", name)

	// The secret of the environment stays there.
	var secret *string

	if stored.ClientSecret != "" {
		sealed, err := serverSecrets(store).Seal(ctx, "", stored.ClientSecret)
		if err != nil {
			return nil, err
		}

		secret = &sealed
	}

	if effective.Configured() {
		connection.Settings, connection.ClientSecret = OIDCSettings(&effective), secret
	} else {
		connection.DraftSettings, connection.DraftClientSecret = OIDCSettings(&effective), secret
	}

	return connection, nil
}

// DropOIDCParameters deletes the parameters the connection replaced, once it
// has changed.
func DropOIDCParameters(ctx context.Context, store db.Service) error {
	for key := range oidcSettingNames {
		if err := store.DeleteSystemParameter(ctx, string(key)); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("delete %s: %w", key, err)
		}
	}

	return nil
}
