package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/system"
	"github.com/fclairamb/solidping/server/internal/systemconfig"
)

// The tests below are not parallel: NewServer writes package-level resolver
// hooks, which -race reports when two servers are built at once.

// ssoLiveEnv is a fully wired server with no SSO provider at boot, plus the
// system service the dashboard's Server Settings > Authentication page saves
// through.
type ssoLiveEnv struct {
	server *Server
	ts     *httptest.Server
	sys    *system.Service
}

func newSSOLiveEnv(t *testing.T) *ssoLiveEnv {
	t.Helper()
	r := require.New(t)
	ctx := context.Background()

	cfg := &config.Config{}
	cfg.Database.Type = dbTypeSQLiteMemory
	cfg.Auth.AccessTokenExpiry = time.Hour
	cfg.Auth.RefreshTokenExpiry = 24 * time.Hour
	cfg.Auth.LocalLoginEnabled = true

	server, err := NewServer(ctx, cfg)
	r.NoError(err)
	t.Cleanup(func() { _ = server.dbService.Close() })

	r.NoError(server.Initialize(ctx))
	r.NoError(server.InitializeSystemConfig(ctx, cfg))
	server.SetupRoutes(ctx)

	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)

	r.NoError(server.dbService.CreateOrganization(ctx, models.NewOrganization("acme", "Acme")))

	sys := system.NewService(server.dbService)
	sys.SetAppConfig(cfg)

	return &ssoLiveEnv{server: server, ts: ts, sys: sys}
}

func (e *ssoLiveEnv) providerTypes(t *testing.T) []string {
	t.Helper()

	resp, err := http.Get(e.ts.URL + "/api/v1/auth/providers") //nolint:noctx // test
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var body struct {
		Data []struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))

	types := make([]string, 0, len(body.Data))
	for _, p := range body.Data {
		types = append(types, p.Type)
	}

	return types
}

// login returns the status and Location of GET /auth/github/login.
func (e *ssoLiveEnv) login(t *testing.T) (int, string) {
	t.Helper()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	resp, err := client.Get(e.ts.URL + "/api/v1/auth/github/login?org=acme") //nolint:noctx // test
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	return resp.StatusCode, resp.Header.Get("Location")
}

func (e *ssoLiveEnv) loginStatus(t *testing.T) int {
	t.Helper()

	status, _ := e.login(t)

	return status
}

func (e *ssoLiveEnv) set(t *testing.T, key string, value any, secret bool) {
	t.Helper()

	_, err := e.sys.SetParameter(context.Background(), key, value, secret)
	require.NoError(t, err, key)
}

func (e *ssoLiveEnv) saveGitHub(t *testing.T) {
	t.Helper()

	// The same writes the GitHub card's Save button sends.
	e.set(t, string(systemconfig.KeyGitHubClientID), "acme-client", false)
	e.set(t, string(systemconfig.KeyGitHubClientSecret), "acme-secret", true)
	e.set(t, string(systemconfig.KeyGitHubEnabled), true, false)
}

// A provider saved on Server Settings > Authentication is live without a
// restart: listed on the login page, its routes answer, and local login may be
// switched off (spec 2026-11-25-02). Switching it off reverts all three. The
// OpenID Connect provider has its own settings: sso_server_api_test.go.
//
//nolint:paralleltest // NewServer writes package-level hooks, see above.
func TestSSOProviderSavedIsLiveWithoutRestart(t *testing.T) {
	r := require.New(t)
	ctx := context.Background()
	env := newSSOLiveEnv(t)
	localLogin := string(systemconfig.KeyLocalLoginEnabled)

	// Boot: nothing configured.
	r.NotContains(env.providerTypes(t), "github")
	r.Equal(http.StatusNotFound, env.loginStatus(t), "the route is mounted but gated")

	_, err := env.sys.SetParameter(ctx, localLogin, false, false)
	r.ErrorIs(err, systemconfig.ErrNoSSOProvider)

	env.saveGitHub(t)

	r.Contains(env.providerTypes(t), "github")

	status, location := env.login(t)
	r.Equal(http.StatusFound, status)
	r.True(strings.HasPrefix(location, "https://github.com/login/oauth/authorize?"), "got %q", location)
	r.Contains(location, "client_id=acme-client")

	_, err = env.sys.SetParameter(ctx, localLogin, false, false)
	r.NoError(err, "local login may be switched off once GitHub is live")

	// Turn local login back on, then disable GitHub: everything reverts.
	env.set(t, localLogin, true, false)
	env.set(t, string(systemconfig.KeyGitHubEnabled), false, false)

	r.NotContains(env.providerTypes(t), "github")
	r.Equal(http.StatusNotFound, env.loginStatus(t))

	_, err = env.sys.SetParameter(ctx, localLogin, false, false)
	r.ErrorIs(err, systemconfig.ErrNoSSOProvider)
}

// Deleting a provider's parameters falls back to the startup config.
//
//nolint:paralleltest // NewServer writes package-level hooks, see above.
func TestSSOParameterDeleteIsLive(t *testing.T) {
	r := require.New(t)
	ctx := context.Background()
	env := newSSOLiveEnv(t)

	env.saveGitHub(t)
	r.Contains(env.providerTypes(t), "github")

	r.NoError(env.sys.DeleteParameter(ctx, string(systemconfig.KeyGitHubEnabled)))
	r.NotContains(env.providerTypes(t), "github")
}

// Login requests read the SSO snapshot while a super admin rewrites it; run
// under -race this asserts the snapshot is published, not mutated in place.
//
//nolint:paralleltest // NewServer writes package-level hooks, see above.
func TestSSOSnapshotConcurrentSaveAndList(t *testing.T) {
	r := require.New(t)
	env := newSSOLiveEnv(t)
	env.saveGitHub(t)

	stop := make(chan struct{})

	var wg sync.WaitGroup

	for range 4 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for {
				select {
				case <-stop:
					return
				default:
				}

				resp, err := http.Get(env.ts.URL + "/api/v1/auth/providers") //nolint:noctx // test
				if err == nil {
					_ = resp.Body.Close()
				}

				_ = env.server.config.SSOProviders()
			}
		}()
	}

	for i := range 20 {
		env.set(t, string(systemconfig.KeyGitHubEnabled), i%2 == 0, false)
	}

	close(stop)
	wg.Wait()

	r.NotContains(env.providerTypes(t), "github", "the last save (i=19) disabled GitHub")
}
