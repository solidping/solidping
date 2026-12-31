package statuspages

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/statuspagelock"
)

const testPagePassword = "correct-horse"

func passwordSetup(t *testing.T) (context.Context, db.Service, *Service, *models.Organization) {
	t.Helper()

	ctx := t.Context()
	r := require.New(t)

	dbService, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbService.Initialize(ctx))
	t.Cleanup(func() { _ = dbService.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbService.CreateOrganization(ctx, org))

	return ctx, dbService, NewService(dbService, &config.Config{}, nil), org
}

// createProtectedPage builds a live page behind a password, through the public
// API surface (CreateStatusPage) rather than by writing the row directly, so
// the test also exercises hashing and validation.
func createProtectedPage(ctx context.Context, t *testing.T, svc *Service) StatusPageResponse {
	t.Helper()

	visibility := models.StatusPageVisibilityPassword
	password := testPagePassword

	page, err := svc.CreateStatusPage(ctx, "acme", &CreateStatusPageRequest{
		Name:       "Acme Status",
		Slug:       testPublicSlug,
		Visibility: &visibility,
		Password:   &password,
	})
	require.NoError(t, err)

	return page
}

// grantedCtx simulates a request that arrived with a valid unlock cookie.
func grantedCtx(ctx context.Context) context.Context {
	return statuspagelock.WithGrant(ctx, func(*models.StatusPage) bool { return true })
}

// TestPasswordPageIsLockedNotMissing is the core distinction the feature
// rests on: `password` answers 401, `private` answers 404. Conflating them
// would make the page unshareable (a customer cannot unlock what looks absent).
func TestPasswordPageIsLockedNotMissing(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, dbService, svc, org := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	_, err := svc.ViewStatusPage(ctx, "acme", testPublicSlug, AllViewOptions())
	r.ErrorIs(err, statuspagelock.ErrLocked)

	// Negative control: the same page made `private` 404s instead.
	page, err := dbService.GetStatusPageBySlug(ctx, org.UID, testPublicSlug)
	r.NoError(err)

	private := models.StatusPageVisibilityPrivate
	r.NoError(dbService.UpdateStatusPage(ctx, page.UID, &models.StatusPageUpdate{Visibility: &private}))

	_, err = svc.ViewStatusPage(ctx, "acme", testPublicSlug, AllViewOptions())
	r.ErrorIs(err, ErrStatusPageNotFound)
}

// TestUnlockedContextSeesThePage is the positive control for the gate: with a
// grant that says yes, the very same call returns the page.
func TestUnlockedContextSeesThePage(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	page, err := svc.ViewStatusPage(grantedCtx(ctx), "acme", testPublicSlug, AllViewOptions())
	r.NoError(err)
	r.Equal(testPublicSlug, page.Slug)
	r.True(page.HasPassword)
}

// TestEveryPublicReadIsGated walks the public read surface. A gate that
// covered the page view but left the summary, the badge or the incident feed
// open would leak exactly the state the password protects.
func TestEveryPublicReadIsGated(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	_, err := svc.ViewStatusPage(ctx, "acme", testPublicSlug, AllViewOptions())
	r.ErrorIs(err, statuspagelock.ErrLocked, "page view")

	_, err = svc.ViewStatusPageSummary(ctx, "acme", testPublicSlug)
	r.ErrorIs(err, statuspagelock.ErrLocked, "summary")

	_, err = svc.GenerateBadge(ctx, "acme", testPublicSlug, BadgeOptions{})
	r.ErrorIs(err, statuspagelock.ErrLocked, "badge")

	_, err = svc.ViewDefaultStatusPage(ctx, "acme", AllViewOptions())
	r.ErrorIs(err, statuspagelock.ErrLocked, "default page view")

	// Positive controls: all four succeed once unlocked, so the assertions
	// above are proving the gate rather than a broken fixture.
	granted := grantedCtx(ctx)

	_, err = svc.ViewStatusPage(granted, "acme", testPublicSlug, AllViewOptions())
	r.NoError(err)

	_, err = svc.ViewStatusPageSummary(granted, "acme", testPublicSlug)
	r.NoError(err)

	_, err = svc.GenerateBadge(granted, "acme", testPublicSlug, BadgeOptions{})
	r.NoError(err)

	_, err = svc.ViewDefaultStatusPage(granted, "acme", AllViewOptions())
	r.NoError(err)
}

// TestUnlockMintsAUsableToken drives the real flow end to end: the right
// password produces a token that the cookie check accepts, and the wrong one
// produces nothing.
func TestUnlockMintsAUsableToken(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, dbService, svc, org := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	_, err := svc.Unlock(ctx, "acme", testPublicSlug, "203.0.113.1", "wrong")
	r.ErrorIs(err, ErrWrongPassword)

	result, err := svc.Unlock(ctx, "acme", testPublicSlug, "203.0.113.1", testPagePassword)
	r.NoError(err)
	r.NotEmpty(result.Token)

	page, err := dbService.GetStatusPageBySlug(ctx, org.UID, testPublicSlug)
	r.NoError(err)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: statuspagelock.CookieName(page.UID), Value: result.Token})
	r.True(statuspagelock.RequestUnlocks(req, page))

	// ...and the page really renders behind that request's grant.
	view, err := svc.ViewStatusPage(
		statuspagelock.WithGrant(ctx, statuspagelock.FromRequest(req)), "acme", testPublicSlug, AllViewOptions())
	r.NoError(err)
	r.Equal(testPublicSlug, view.Slug)
}

// TestChangingThePasswordInvalidatesOutstandingUnlocks is the property that
// justifies deriving the cookie key from the stored hash: revocation is free.
func TestChangingThePasswordInvalidatesOutstandingUnlocks(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, dbService, svc, org := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	result, err := svc.Unlock(ctx, "acme", testPublicSlug, "203.0.113.1", testPagePassword)
	r.NoError(err)

	page, err := dbService.GetStatusPageBySlug(ctx, org.UID, testPublicSlug)
	r.NoError(err)

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: statuspagelock.CookieName(page.UID), Value: result.Token})
	r.True(statuspagelock.RequestUnlocks(req, page), "positive control before the rotation")

	newPassword := "a-different-secret"
	_, err = svc.UpdateStatusPage(ctx, "acme", testPublicSlug, &UpdateStatusPageRequest{Password: &newPassword})
	r.NoError(err)

	rotated, err := dbService.GetStatusPageBySlug(ctx, org.UID, testPublicSlug)
	r.NoError(err)
	r.False(statuspagelock.RequestUnlocks(req, rotated), "the old cookie must stop working")
}

// TestPasswordVisibilityRequiresAPassword covers both halves of the rule: you
// cannot switch a page to `password` without one, and you cannot strip the
// password off a page that is still in that mode (which would leave a page
// nobody can open).
func TestPasswordVisibilityRequiresAPassword(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)

	visibility := models.StatusPageVisibilityPassword

	_, err := svc.CreateStatusPage(ctx, "acme", &CreateStatusPageRequest{
		Name: "No Password", Slug: "no-password", Visibility: &visibility,
	})
	r.ErrorIs(err, ErrPasswordRequired)

	createProtectedPage(ctx, t, svc)

	empty := ""
	_, err = svc.UpdateStatusPage(ctx, "acme", testPublicSlug, &UpdateStatusPageRequest{Password: &empty})
	r.ErrorIs(err, ErrPasswordRequired)

	// Leaving `password` visibility, on the other hand, may clear it.
	public := models.StatusPageVisibilityPublic
	_, err = svc.UpdateStatusPage(ctx, "acme", testPublicSlug, &UpdateStatusPageRequest{
		Visibility: &public, Password: &empty,
	})
	r.NoError(err)

	page, err := svc.ViewStatusPage(ctx, "acme", testPublicSlug, AllViewOptions())
	r.NoError(err)
	r.False(page.HasPassword)
}

// TestSavingAnUnrelatedFieldKeepsThePassword: re-saving the form with an empty
// password field must not silently unlock the page.
func TestSavingAnUnrelatedFieldKeepsThePassword(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	name := "Renamed"
	_, err := svc.UpdateStatusPage(ctx, "acme", testPublicSlug, &UpdateStatusPageRequest{Name: &name})
	r.NoError(err)

	_, err = svc.ViewStatusPage(ctx, "acme", testPublicSlug, AllViewOptions())
	r.ErrorIs(err, statuspagelock.ErrLocked)
}

// TestInvalidVisibilityIsRejected keeps the free-form column honest — there is
// no database check constraint, so this validation IS the gate.
func TestInvalidVisibilityIsRejected(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)

	bogus := "unlisted"
	_, err := svc.CreateStatusPage(ctx, "acme", &CreateStatusPageRequest{
		Name: "Bogus", Slug: "bogus", Visibility: &bogus,
	})
	r.ErrorIs(err, ErrInvalidVisibility)
}

// TestShortPasswordIsRejected pins the length floor.
func TestShortPasswordIsRejected(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)

	visibility := models.StatusPageVisibilityPassword
	short := "abc"

	_, err := svc.CreateStatusPage(ctx, "acme", &CreateStatusPageRequest{
		Name: "Short", Slug: "short", Visibility: &visibility, Password: &short,
	})
	r.ErrorIs(err, ErrPasswordTooShort)
}

// TestUnlockIsRateLimited proves the brute-force ceiling exists, and that it
// is keyed per (IP, page) rather than globally — a second page must not be
// collateral damage of the first one's attempts.
func TestUnlockIsRateLimited(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	ctx, _, svc, _ := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	visibility := models.StatusPageVisibilityPassword
	password := testPagePassword
	_, err := svc.CreateStatusPage(ctx, "acme", &CreateStatusPageRequest{
		Name: "Second", Slug: "second", Visibility: &visibility, Password: &password,
	})
	r.NoError(err)

	var lastErr error
	for range unlockAttemptsPerWindow + 1 {
		_, lastErr = svc.Unlock(ctx, "acme", testPublicSlug, "198.51.100.7", "guess")
	}

	r.ErrorIs(lastErr, ErrTooManyUnlockAttempts)

	// Same IP, different page: still allowed, and still able to succeed.
	_, err = svc.Unlock(ctx, "acme", "second", "198.51.100.7", testPagePassword)
	r.NoError(err)
}

// TestExpiredAndForgedTokensAreRejected covers the token format's own guards
// without going through the service.
func TestExpiredAndForgedTokensAreRejected(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	const hash = "$argon2id$fake-but-stable"

	now := time.Now()

	valid := statuspagelock.Issue(hash, "page-1", now, time.Hour)
	r.True(statuspagelock.Valid(hash, "page-1", valid, now))

	expired := statuspagelock.Issue(hash, "page-1", now.Add(-2*time.Hour), time.Hour)
	r.False(statuspagelock.Valid(hash, "page-1", expired, now), "an expired token must not unlock")

	r.False(statuspagelock.Valid(hash, "page-2", valid, now), "a token for one page must not unlock another")
	r.False(statuspagelock.Valid("other-hash", "page-1", valid, now), "a token must not survive a password change")
	r.False(statuspagelock.Valid(hash, "page-1", "9999999999.forged", now))
	r.False(statuspagelock.Valid(hash, "page-1", "not-a-token", now))
}

// TestNoGrantMeansDenied pins the deny-by-default: a caller that never went
// through the request middleware (MCP, a job) cannot read a protected page.
func TestNoGrantMeansDenied(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	page := &models.StatusPage{
		UID:          "page-1",
		Enabled:      true,
		Visibility:   models.StatusPageVisibilityPassword,
		PasswordHash: strPointer("$argon2id$whatever"),
	}

	r.False(statuspagelock.Allows(context.Background(), page))

	// A page that is not protected needs no grant at all.
	page.Visibility = models.StatusPageVisibilityPublic
	r.True(statuspagelock.Allows(context.Background(), page))
}

// TestPasswordPageWithNoHashIsNotServable covers the inconsistent row: a
// `password` page whose hash went missing must fail closed, not fall back to
// public.
func TestPasswordPageWithNoHashIsNotServable(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	page := &models.StatusPage{
		UID:        "page-1",
		Enabled:    true,
		Visibility: models.StatusPageVisibilityPassword,
	}

	r.False(statuspagelock.Visible(page))
	r.False(statuspagelock.Protected(page))
}

func strPointer(s string) *string { return &s }

// unlockWorld drives the public unlock route of one protected page.
type unlockWorld struct {
	handler *Handler
	router  http.Handler
}

func newUnlockWorld(t *testing.T, trustedProxies int) *unlockWorld {
	t.Helper()

	ctx, _, svc, _ := passwordSetup(t)
	createProtectedPage(ctx, t, svc)

	cfg := &config.Config{}
	cfg.Server.RateLimiting.TrustedProxies = trustedProxies

	handler := NewHandler(svc, cfg)
	router := httpx.New()
	router.POST("/status-pages/:org/:slug/unlock", handler.Unlock)

	return &unlockWorld{handler: handler, router: router}
}

// unlock posts password from the peer remoteAddr and returns the status code.
func (w *unlockWorld) unlock(ctx context.Context, remoteAddr, forwardedFor, password string) int {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost,
		"/status-pages/acme/"+testPublicSlug+"/unlock", strings.NewReader(`{"password":"`+password+`"}`))
	req.RemoteAddr = remoteAddr

	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}

	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)

	return rec.Code
}

// TestUnlockLimitCannotBeDodged pins spec 2026-12-31-07: nothing the caller
// picks (a forwarding header, a source port) buys a fresh budget.
func TestUnlockLimitCannotBeDodged(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		request func(i int) (remoteAddr, forwardedFor string)
	}{
		{"a different X-Forwarded-For each time", func(i int) (string, string) {
			return "192.0.2.10:5555", fmt.Sprintf("203.0.113.%d", i)
		}},
		{"a different source port each time", func(i int) (string, string) {
			return fmt.Sprintf("192.0.2.10:%d", 5000+i), ""
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			world := newUnlockWorld(t, 0)

			for i := range unlockAttemptsPerWindow {
				remoteAddr, forwardedFor := tc.request(i)
				r.Equal(http.StatusUnauthorized, world.unlock(t.Context(), remoteAddr, forwardedFor, "wrong"))
			}

			remoteAddr, forwardedFor := tc.request(unlockAttemptsPerWindow)
			r.Equal(http.StatusTooManyRequests, world.unlock(t.Context(), remoteAddr, forwardedFor, "wrong"))
			r.Equal(http.StatusTooManyRequests, world.unlock(t.Context(), remoteAddr, forwardedFor, testPagePassword),
				"past the budget the password is not even checked")
		})
	}
}

// TestRightPasswordsDoNotUseTheUnlockBudget: a page read by many people behind
// one address must not lock itself.
func TestRightPasswordsDoNotUseTheUnlockBudget(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	const peer = "192.0.2.10:5555"

	world := newUnlockWorld(t, 0)

	for range unlockAttemptsPerWindow + 2 {
		r.Equal(http.StatusNoContent, world.unlock(t.Context(), peer, "", testPagePassword))
	}

	// The whole budget is left for wrong ones, and its last attempt still opens
	// the page without refilling it.
	for range unlockAttemptsPerWindow - 1 {
		r.Equal(http.StatusUnauthorized, world.unlock(t.Context(), peer, "", "wrong"))
	}

	r.Equal(http.StatusNoContent, world.unlock(t.Context(), peer, "", testPagePassword))
	r.Equal(http.StatusUnauthorized, world.unlock(t.Context(), peer, "", "wrong"))
	r.Equal(http.StatusTooManyRequests, world.unlock(t.Context(), peer, "", "wrong"))
}

// TestParallelUnlocksShareTheBudget: the slot is taken before the hash, so a
// burst never gets more verifications than the limit.
func TestParallelUnlocksShareTheBudget(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	const extra = 15

	world := newUnlockWorld(t, 0)
	codes := make([]int, unlockAttemptsPerWindow+extra)
	start := make(chan struct{})

	var group sync.WaitGroup

	for i := range codes {
		group.Go(func() {
			<-start

			codes[i] = world.unlock(t.Context(), "192.0.2.10:5555", "", "wrong")
		})
	}

	close(start)
	group.Wait()

	counts := map[int]int{}
	for _, code := range codes {
		counts[code]++
	}

	r.Equal(map[int]int{
		http.StatusUnauthorized:    unlockAttemptsPerWindow,
		http.StatusTooManyRequests: extra,
	}, counts)
}

// TestUnlockLimitBehindADeclaredProxy is the positive control: with the proxy
// declared, its clients have separate budgets.
func TestUnlockLimitBehindADeclaredProxy(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	const proxy = "192.0.2.10:5555"

	world := newUnlockWorld(t, 1)

	for range unlockAttemptsPerWindow {
		r.Equal(http.StatusUnauthorized, world.unlock(t.Context(), proxy, "203.0.113.1", "wrong"))
	}

	r.Equal(http.StatusTooManyRequests, world.unlock(t.Context(), proxy, "203.0.113.1", "wrong"))
	r.Equal(http.StatusUnauthorized, world.unlock(t.Context(), proxy, "203.0.113.2", "wrong"))
	r.Equal(http.StatusTooManyRequests, world.unlock(t.Context(), proxy, "203.0.113.2, 203.0.113.1", "wrong"),
		"what the client wrote left of the proxy's entry is ignored")
}

// TestUnlockWarnsAboutAnUndeclaredProxy checks the route reports it.
func TestUnlockWarnsAboutAnUndeclaredProxy(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	var logs bytes.Buffer

	world := newUnlockWorld(t, 0)
	r.Same(base.ProcessProxyWarning(), world.handler.proxyWarning, "one warning per process, whatever the limit")
	world.handler.proxyWarning = base.NewUndeclaredProxyWarning(slog.New(slog.NewTextHandler(&logs, nil)))

	world.unlock(t.Context(), "192.0.2.10:5555", "", "wrong")
	r.Empty(logs.String())

	world.unlock(t.Context(), "192.0.2.10:5555", "203.0.113.1", "wrong")
	world.unlock(t.Context(), "192.0.2.10:5555", "203.0.113.2", "wrong")
	r.Equal(1, strings.Count(logs.String(), "SP_SERVER_RATE_LIMITING_TRUSTED_PROXIES"))
}
