package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestLogin_WrongPasswordsAreLimited drives the real routes: an eleventh
// password from one connection address is refused with Retry-After, and a
// changing X-Forwarded-For buys no fresh budget while no proxy is declared
// (spec 2027-01-01-03).
func TestLogin_WrongPasswordsAreLimited(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		trustedProxies int
		forwardedFor   func(i int) string
		wantLimited    bool
	}{
		{"no header", 0, func(int) string { return "" }, true},
		{"changing header from an undeclared proxy", 0, func(i int) string { return fmt.Sprintf("203.0.113.%d", i) }, true},
		{"clients of a declared proxy", 1, func(i int) string { return fmt.Sprintf("203.0.113.%d", i) }, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			ctx := context.Background()

			cfg := &config.Config{}
			cfg.Database.Type = dbTypeSQLiteMemory
			cfg.Server.RateLimiting.TrustedProxies = tt.trustedProxies
			cfg.FileStorage.Type = "local"
			cfg.FileStorage.LocalRoot = t.TempDir()

			server, err := NewServer(ctx, cfg)
			r.NoError(err)
			t.Cleanup(func() { _ = server.dbService.Close() })

			r.NoError(server.Initialize(ctx))
			r.NoError(server.InitializeSystemConfig(ctx, cfg))
			server.SetupRoutes(ctx)

			user := models.NewUser("alice@acme.com")
			hash := "$plaintext$right-password"
			user.PasswordHash = &hash
			r.NoError(server.dbService.CreateUser(ctx, user))

			login := func(i int, password string) *httptest.ResponseRecorder {
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/auth/login",
					strings.NewReader(`{"email":"alice@acme.com","password":"`+password+`"}`))
				req.RemoteAddr = fmt.Sprintf("192.0.2.10:%d", 5000+i)

				if header := tt.forwardedFor(i); header != "" {
					req.Header.Set("X-Forwarded-For", header)
				}

				rec := httptest.NewRecorder()
				server.Handler().ServeHTTP(rec, req)

				return rec
			}

			for i := range 10 {
				r.Equal(http.StatusUnauthorized, login(i, "wrong-password").Code)
			}

			rec := login(10, "right-password")
			if !tt.wantLimited {
				r.Equal(http.StatusOK, rec.Code, rec.Body.String())

				return
			}

			r.Equal(http.StatusTooManyRequests, rec.Code, rec.Body.String())
			r.Contains(rec.Body.String(), "RATE_LIMITED")

			retryAfter, err := strconv.Atoi(rec.Header().Get("Retry-After"))
			r.NoError(err)
			r.InDelta(900, retryAfter, 60)
		})
	}
}
