package system

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

// The lock-out guard (spec 2026-11-21-02): local login cannot be switched off
// through the API while no SSO provider is enabled.
func TestSetParameterRefusesLocalLoginOffWithoutSSO(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := context.Background()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	key := string(systemconfig.KeyLocalLoginEnabled)
	cfg := &config.Config{}

	svc := NewService(dbSvc)
	svc.SetAppConfig(cfg)

	_, err = svc.SetParameter(ctx, key, false, false)
	r.ErrorIs(err, ErrInvalidParameter)
	r.ErrorIs(err, systemconfig.ErrNoSSOProvider)

	stored, err := dbSvc.GetSystemParameter(ctx, key)
	r.NoError(err)
	r.Nil(stored, "the refused value is not persisted")

	_, err = svc.SetParameter(ctx, key, true, false)
	r.NoError(err, "turning it on is always allowed")

	// Saved through the same service, the provider is live at once (spec
	// 2026-11-25-02): no restart between the two saves.
	for k, v := range map[systemconfig.ParameterKey]any{
		systemconfig.KeyGitHubClientID:     "id",
		systemconfig.KeyGitHubClientSecret: "s",
		systemconfig.KeyGitHubEnabled:      true,
	} {
		_, err = svc.SetParameter(ctx, string(k), v, k == systemconfig.KeyGitHubClientSecret)
		r.NoError(err)
	}

	_, err = svc.SetParameter(ctx, key, false, false)
	r.NoError(err, "allowed once an SSO provider is enabled")
}

// The OpenID Connect provider is a connection (spec 2026-12-31-01): a parameter
// nothing reads is refused, and an old one can still be deleted.
func TestSetParameterRefusesTheOIDCProvider(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	svc := NewService(dbSvc)
	svc.SetAppConfig(&config.Config{})

	key := string(systemconfig.KeyOIDCIssuerURL)
	_, err = svc.SetParameter(ctx, key, "https://idp.acme.com", false)
	r.ErrorIs(err, ErrInvalidParameter)
	r.ErrorContains(err, "/api/v1/system/identity-provider")

	r.NoError(dbSvc.SetSystemParameter(ctx, key, "https://idp.acme.com", false))
	r.NoError(svc.DeleteParameter(ctx, key))
}
