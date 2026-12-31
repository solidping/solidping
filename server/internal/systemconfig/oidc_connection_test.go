package systemconfig_test

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/db/sysparamseal"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

const (
	acmeIssuer = "https://sso.acme.com/realms/acme"
	acmeSecret = "s3cret"
)

// oidcStore is a database with a master key, like the one of a server.
func oidcStore(t *testing.T) db.Service {
	t.Helper()

	r := require.New(t)

	raw, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(raw.Initialize(t.Context()))
	t.Cleanup(func() { _ = raw.Close() })

	masterKey := make([]byte, 32)
	_, err = rand.Read(masterKey)
	r.NoError(err)

	sealer, err := credentials.NewSystemSealer(masterKey, raw)
	r.NoError(err)

	return sysparamseal.Wrap(raw, sealer, systemconfig.ShouldSealParameter)
}

func setOIDC(t *testing.T, store db.Service, values map[systemconfig.ParameterKey]any) {
	t.Helper()

	for key, value := range values {
		require.NoError(t, store.SetSystemParameter(
			t.Context(), string(key), value, key == systemconfig.KeyOIDCClientSecret))
	}
}

func completeOIDC() map[systemconfig.ParameterKey]any {
	return map[systemconfig.ParameterKey]any{
		systemconfig.KeyOIDCEnabled: true, systemconfig.KeyOIDCDisplayName: "Keycloak",
		systemconfig.KeyOIDCIssuerURL: acmeIssuer, systemconfig.KeyOIDCClientID: "solidping",
		systemconfig.KeyOIDCClientSecret: acmeSecret, systemconfig.KeyOIDCSuperAdminGroups: "ops, sre",
	}
}

// bootOIDC is what a server does at start.
func bootOIDC(t *testing.T, store db.Service, cfg *config.Config) {
	t.Helper()

	require.NoError(t, systemconfig.AdoptOIDCParameters(t.Context(), store, cfg))
	require.NoError(t, systemconfig.NewService(store, cfg).Initialize(t.Context()))
}

// A provider set up with the parameters keeps signing people in, from the
// connection.
func TestAdoptOIDCParameters(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	store := oidcStore(t)
	setOIDC(t, store, completeOIDC())

	user := models.NewUser("alice@acme.com")
	r.NoError(store.CreateUser(ctx, user))
	r.NoError(store.CreateUserProvider(ctx, models.NewUserProvider(user.UID, models.ProviderTypeOIDC, "sub-1")))

	cfg := &config.Config{}
	bootOIDC(t, store, cfg)

	want := config.OIDCOAuthConfig{
		Enabled: true, DisplayName: "Keycloak", IssuerURL: acmeIssuer, ClientID: "solidping",
		ClientSecret: acmeSecret, SuperAdminGroups: "ops, sre",
	}
	r.Equal(want, cfg.SSO().OIDC)
	r.Equal(want, cfg.OIDC, "the startup job reads the boot config")

	connection, err := store.GetSSOConnection(ctx, "")
	r.NoError(err)
	r.True(connection.Active())
	r.Equal("keycloak", connection.Settings.Preset)
	r.NotContains(*connection.ClientSecret, acmeSecret)
	r.True(credentials.RequiresKey(*connection.ClientSecret))

	identity, err := store.GetSSOIdentity(ctx, connection.UID, "sub-1")
	r.NoError(err)
	r.Equal(user.UID, identity.UserUID)

	// The parameters are not read any more, whoever changes them.
	setOIDC(t, store, map[systemconfig.ParameterKey]any{systemconfig.KeyOIDCClientID: "other"})
	bootOIDC(t, store, &config.Config{})
	r.NoError(systemconfig.RefreshSSOConfig(ctx, store, cfg))
	r.Equal(want, cfg.SSO().OIDC)

	r.NoError(systemconfig.DropOIDCParameters(ctx, store))
	r.NoError(systemconfig.DropOIDCParameters(ctx, store), "deleting them twice is fine")
	r.NoError(store.DeleteSSOConnection(ctx, connection.UID))
	r.NoError(systemconfig.RefreshSSOConfig(ctx, store, cfg))
	r.Equal(config.OIDCOAuthConfig{}, cfg.SSO().OIDC)
}

// What nobody could sign in with becomes a draft.
func TestAdoptOIDCParametersAsADraft(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(map[systemconfig.ParameterKey]any){
		"switched off":     func(p map[systemconfig.ParameterKey]any) { p[systemconfig.KeyOIDCEnabled] = false },
		"without a secret": func(p map[systemconfig.ParameterKey]any) { delete(p, systemconfig.KeyOIDCClientSecret) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			store := oidcStore(t)
			params := completeOIDC()
			change(params)
			setOIDC(t, store, params)

			cfg := &config.Config{}
			bootOIDC(t, store, cfg)
			r.False(cfg.SSO().OIDC.Configured())

			connection, err := store.GetSSOConnection(t.Context(), "")
			r.NoError(err)
			r.Nil(connection.Settings)
			r.Equal(acmeIssuer, connection.DraftSettings.Issuer)
			r.Equal("Keycloak", connection.Name)
		})
	}
}

func TestAdoptOIDCParametersWithoutAny(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	store := oidcStore(t)
	setOIDC(t, store, map[systemconfig.ParameterKey]any{systemconfig.KeyOIDCEnabled: false})

	bootOIDC(t, store, &config.Config{})

	_, err := store.GetSSOConnection(t.Context(), "")
	r.Error(err, "there is nothing to keep")
}

// SP_OIDC_* wins over the connection, and its secret is not copied to the
// database.
func TestOIDCEnvironmentWins(t *testing.T) {
	r := require.New(t)
	ctx := t.Context()
	store := oidcStore(t)

	params := completeOIDC()
	delete(params, systemconfig.KeyOIDCClientSecret)
	setOIDC(t, store, params)
	t.Setenv("SP_OIDC_CLIENT_SECRET", "from-env")
	t.Setenv("SP_OIDC_SUPER_ADMIN_GROUPS", "root")

	cfg := &config.Config{}
	bootOIDC(t, store, cfg)
	r.True(cfg.SSO().OIDC.Configured())
	r.Equal("from-env", cfg.SSO().OIDC.ClientSecret)
	r.Equal("root", cfg.SSO().OIDC.SuperAdminGroups)

	connection, err := store.GetSSOConnection(ctx, "")
	r.NoError(err)
	r.NotNil(connection.Settings)
	r.Nil(connection.ClientSecret)

	oidc := config.OIDCOAuthConfig{ClientID: "mine"}
	r.ElementsMatch([]string{"clientSecret", "superAdminGroups"}, systemconfig.ApplyOIDCEnvironment(&oidc))
	r.Equal(config.OIDCOAuthConfig{ClientID: "mine", ClientSecret: "from-env", SuperAdminGroups: "root"}, oidc)
	outside := systemconfig.OIDCOutsideConnection(cfg)
	r.False(outside.Configured())
}

// A server set up by its environment alone has no connection to adopt, and the
// one that keeps its links only gives it a name.
func TestOIDCFromTheConfigurationAlone(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	store := oidcStore(t)
	fromFile := config.OIDCOAuthConfig{
		Enabled: true, IssuerURL: acmeIssuer, ClientID: "solidping", ClientSecret: acmeSecret,
	}

	cfg := &config.Config{OIDC: fromFile}
	bootOIDC(t, store, cfg)
	r.Equal(fromFile, cfg.SSO().OIDC)

	connection, err := store.EnsureServerSSOConnection(ctx, models.NewSSOConnection("", "Acme"))
	r.NoError(err)
	r.NoError(systemconfig.RefreshSSOConfig(ctx, store, cfg))

	named := fromFile
	named.DisplayName = "Acme"
	r.Equal(named, cfg.SSO().OIDC)

	// Settings without a secret use the one of the configuration.
	connection.Settings = &models.SSOSettings{Issuer: "https://new.acme.com", ClientID: "new"}
	r.NoError(store.SaveSSOConnection(ctx, connection))
	r.NoError(systemconfig.RefreshSSOConfig(ctx, store, cfg))
	r.Equal("https://new.acme.com", cfg.SSO().OIDC.IssuerURL)
	r.Equal(acmeSecret, cfg.SSO().OIDC.ClientSecret)

	outside := systemconfig.OIDCOutsideConnection(cfg)
	r.True(outside.Configured())
}
