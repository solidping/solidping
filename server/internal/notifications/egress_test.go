package notifications

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// loopbackJobCtx is newJobCtx carrying an enforcing egress guard, so a sender
// under test goes through the same policy production wiring gives it (spec
// 2026-09-25-20) instead of the "no policy" default every other sender test
// in this package uses.
func loopbackJobCtx() *jobdef.JobContext {
	return &jobdef.JobContext{
		Logger:   slog.Default(),
		Services: &services.Registry{EgressGuard: egress.New(false)},
	}
}

// TestWebhookSender_Send_RefusesLoopbackTarget is the spec's "sender test":
// a webhook pointing at a loopback test server under an enforcing egress
// policy fails delivery with a clear error and issues no request at all —
// the defensive ValidateSenderURL check inside Send runs before any HTTP call
// is attempted, so the test server's handler must never fire.
func TestWebhookSender_Send_RefusesLoopbackTarget(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var requestsReceived atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestsReceived.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	payload := testPayload(models.JSONMap{"url": srv.URL})

	sender := &WebhookSender{}
	err := sender.Send(context.Background(), loopbackJobCtx(), payload)

	r.Error(err)
	r.ErrorIs(err, ErrSenderURLInvalid)

	var denied *egress.DeniedError
	r.ErrorAs(err, &denied)

	r.Zero(requestsReceived.Load(), "the loopback server must never receive a request")
	r.Nil(payload.DeliveryDetails, "a pre-flight rejection produces no delivery artifacts")
}

// TestWebhookSender_Send_AllowsLoopbackWhenPrivateTargetsAllowed is the
// control: the same loopback target succeeds once the guard allows private
// targets (self-hosted/test-mode default), proving the refusal above is the
// policy, not a broken loopback dial.
func TestWebhookSender_Send_AllowsLoopbackWhenPrivateTargetsAllowed(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var requestsReceived atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestsReceived.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	payload := testPayload(models.JSONMap{"url": srv.URL})

	sender := &WebhookSender{}
	jctx := &jobdef.JobContext{
		Logger:   slog.Default(),
		Services: &services.Registry{EgressGuard: egress.New(true)},
	}

	err := sender.Send(context.Background(), jctx, payload)
	r.NoError(err)
	r.Equal(int32(1), requestsReceived.Load())
}

// TestEgressGuardFrom_NilSafety pins the fallback every sender relies on: a
// bare JobContext (no Services) or a nil JobContext both resolve to a nil
// guard, i.e. "no policy" — the construction every sender's other unit tests
// use.
func TestEgressGuardFrom_NilSafety(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	r.Nil(egressGuardFrom(nil))
	r.Nil(egressGuardFrom(&jobdef.JobContext{}))
	r.Nil(egressGuardFrom(newJobCtx()))

	guard := egress.New(false)
	r.Same(guard, egressGuardFrom(&jobdef.JobContext{Services: &services.Registry{EgressGuard: guard}}))
}

// senderEgressCase describes a sender to testSenderEgress. start runs a fresh
// fake receiver and returns its URL and its request count.
type senderEgressCase struct {
	sender  Sender
	payload func(baseURL string) *Payload
	start   func(t *testing.T) (string, func() int)
}

func (c senderEgressCase) send(t *testing.T, guard *egress.Guard, baseURL string) error {
	t.Helper()

	return c.sender.Send(t.Context(), &jobdef.JobContext{
		Logger:   slog.Default(),
		Services: &services.Registry{EgressGuard: guard},
	}, c.payload(baseURL))
}

// requireRefused checks that err is the policy's refusal and that no job
// would send again because of it.
func requireRefused(t *testing.T, err error) {
	t.Helper()

	r := require.New(t)
	r.ErrorIs(err, egress.ErrDenied)
	r.ErrorContains(err, egress.EnvAllowPrivate, "the message names the operator's switch")
	r.False(IsNetworkError(err), "the notification job retries a network error: %v", err)
	r.False(jobdef.IsRetryable(err))
}

// testSenderEgress is the egress policy contract of a sender posting to a URL
// that an organization admin chose.
func testSenderEgress(t *testing.T, sender senderEgressCase) {
	t.Helper()

	t.Run("a private address is refused before any request", func(t *testing.T) {
		t.Parallel()

		url, hits := sender.start(t)

		err := sender.send(t, egress.New(false), url)
		requireRefused(t, err)
		require.ErrorIs(t, err, ErrSenderURLInvalid)
		require.Zero(t, hits())
	})

	t.Run("a public name that turns private is refused when connecting", func(t *testing.T) {
		t.Parallel()

		url, hits := sender.start(t)
		_, port, err := net.SplitHostPort(strings.TrimPrefix(url, "http://"))
		require.NoError(t, err)

		guard, lookups := rebindingGuard()

		requireRefused(t, sender.send(t, guard, "http://hooks.acme.test:"+port))
		require.Equal(t, int32(2), lookups.Load(), "validated once, then resolved again to connect")
		require.Zero(t, hits())
	})

	t.Run("a redirect to a private address is not followed", func(t *testing.T) {
		t.Parallel()

		url, hits := sender.start(t)

		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "[::1]:0")
		require.NoError(t, err)

		var hops atomic.Int32

		hop := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			hops.Add(1)
			http.Redirect(w, req, url, http.StatusTemporaryRedirect)
		}))
		_ = hop.Listener.Close()
		hop.Listener = listener
		hop.Start()
		t.Cleanup(hop.Close)

		guard := egress.New(false, egress.WithPublicOverride(net.ParseIP("::1")))

		requireRefused(t, sender.send(t, guard, hop.URL))
		require.Equal(t, int32(1), hops.Load())
		require.Zero(t, hits())
	})

	for name, guard := range map[string]*egress.Guard{
		"an accepted address is delivered to": egress.New(false, egress.WithPublicOverride(net.ParseIP("127.0.0.1"))),
		"private targets allowed":             egress.New(true),
		"no policy":                           nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			url, hits := sender.start(t)

			require.NoError(t, sender.send(t, guard, url))
			require.Equal(t, 1, hits())
		})
	}
}

// rebindingGuard is an enforcing guard whose resolver answers a public address
// once, then a loopback one.
func rebindingGuard() (*egress.Guard, *atomic.Int32) {
	lookups := &atomic.Int32{}

	return egress.New(false, egress.WithLookup(func(context.Context, string) ([]net.IPAddr, error) {
		if lookups.Add(1) == 1 {
			return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
		}

		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	})), lookups
}

// unguardedClientFiles lists the files that may build a client without the
// egress policy, each with its reason.
//
//nolint:gochecknoglobals // constant lookup table
var unguardedClientFiles = map[string]string{
	"pagerduty.go": "posts to the fixed events.pagerduty.com",
	"pushover.go":  "posts to the fixed api.pushover.net",
}

// TestSendersUseTheEgressPolicy keeps a new sender from skipping the policy:
// no production file of the packages that deliver notifications builds an
// unguarded client, except the ones listed above.
func TestSendersUseTheEgressPolicy(t *testing.T) {
	t.Parallel()

	found := map[string]bool{}

	for _, dir := range []string{".", "../webpush"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files)

		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}

			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			require.NoError(t, err)

			ast.Inspect(file, func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok {
					return true
				}

				pkg, ok := selector.X.(*ast.Ident)
				if !ok {
					return true
				}

				switch pkg.Name + "." + selector.Sel.Name {
				case "httpclientpool.NewClient", "http.DefaultClient", "http.DefaultTransport",
					"http.Get", "http.Head", "http.Post", "http.PostForm":
					found[path] = true

					assert.Contains(t, unguardedClientFiles, path,
						"%s uses %s.%s: a URL that a user chose needs httpclientpool.NewGuardedClient",
						path, pkg.Name, selector.Sel.Name)
				}

				return true
			})
		}
	}

	for path := range unguardedClientFiles {
		assert.True(t, found[path], "%s no longer needs its exception", path)
	}
}
