package checkreputation

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkreputation/config"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/version"
)

const testKey = "secret-api-key-1234"

// recorder is a fake provider: it records the requests and answers them.
type recorder struct {
	mu       sync.Mutex
	requests []*http.Request
	forms    []string
	handler  http.HandlerFunc
}

func newRecorder(t *testing.T, handler http.HandlerFunc) (*recorder, string) {
	t.Helper()

	rec := &recorder{handler: handler}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		rec.mu.Lock()
		rec.requests = append(rec.requests, r.Clone(context.WithoutCancel(r.Context())))
		rec.forms = append(rec.forms, r.PostForm.Encode())
		rec.mu.Unlock()

		rec.handler(w, r)
	}))
	t.Cleanup(server.Close)

	return rec, server.URL
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.requests)
}

func reply(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func run(ctx context.Context, t *testing.T, checker *ReputationChecker, cfg *ReputationConfig) *checkerdef.Result {
	t.Helper()

	result, err := checker.Execute(ctx, cfg)
	require.NoError(t, err)
	assertKeyNeverStored(t, result)

	return result
}

// assertKeyNeverStored: the key is in no output, error or diagnostic.
func assertKeyNeverStored(t *testing.T, result *checkerdef.Result) {
	t.Helper()

	require.NotContains(t, fmt.Sprintf("%v %+v", result.Output, result.Diagnostics), testKey)
}

func webRiskConfig() *ReputationConfig {
	return &ReputationConfig{URL: "https://acme.com/?a=1&b=2", APIKey: testKey}
}

func TestWebRiskClean(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	rec, base := newRecorder(t, reply(http.StatusOK, "{}"))

	result := run(t.Context(), t, &ReputationChecker{webRiskURL: base}, webRiskConfig())
	r.Equal(checkerdef.StatusUp, result.Status)
	r.Equal(checkconfig.ProviderGoogleWebRisk, result.Output[outputKeyProvider])

	req := rec.requests[0]
	r.Equal("/v1/uris:search", req.URL.Path)
	r.Equal("https://acme.com/?a=1&b=2", req.URL.Query().Get("uri"))
	r.Equal([]string{"MALWARE", "SOCIAL_ENGINEERING", "UNWANTED_SOFTWARE"}, req.URL.Query()["threatTypes"])
	r.Equal(testKey, req.Header.Get(headerGoogleKey))
	r.NotContains(req.URL.String(), testKey)
}

func TestWebRiskListed(t *testing.T) {
	t.Parallel()

	const advisory = " Advisory provided by Google: https://docs.cloud.google.com/web-risk/docs/advisory"

	cases := []struct {
		types string
		want  string
	}{
		{`["SOCIAL_ENGINEERING"]`, "possible phishing"},
		{`["MALWARE","SOCIAL_ENGINEERING"]`, "possible malware and possible phishing"},
		{
			`["MALWARE","SOCIAL_ENGINEERING","UNWANTED_SOFTWARE"]`,
			"possible malware, possible phishing and possible unwanted software",
		},
		{`["NEW_KIND"]`, "a possible threat"},
	}

	for _, tc := range cases {
		t.Run(tc.types, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			_, base := newRecorder(t, reply(http.StatusOK,
				`{"threat":{"threatTypes":`+tc.types+`,"expireTime":"2027-01-01T00:00:00Z"}}`))

			result := run(t.Context(), t, &ReputationChecker{webRiskURL: base}, webRiskConfig())
			r.Equal(checkerdef.StatusDown, result.Status)
			r.Equal("acme.com may be unsafe: Google lists it for "+tc.want+"."+advisory,
				result.Output[checkerdef.OutputKeyMessage])
			r.Equal("2027-01-01T00:00:00Z", result.Output[outputKeyExpireTime])
			r.NotEmpty(result.Output[outputKeyThreatTypes])
		})
	}
}

func TestWebRiskFailures(t *testing.T) {
	t.Parallel()

	googleError := `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"API key ` + testKey + ` is restricted"}}`
	long := `{"error":{"status":"INTERNAL","message":"` + strings.Repeat("x", 1000) + `"}}`

	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    checkerdef.Status
	}{
		{"400", reply(http.StatusBadRequest, googleError), checkerdef.StatusError},
		{"401", reply(http.StatusUnauthorized, googleError), checkerdef.StatusError},
		{"403", reply(http.StatusForbidden, googleError), checkerdef.StatusError},
		{"429", reply(http.StatusTooManyRequests, googleError), checkerdef.StatusWarning},
		{"500", reply(http.StatusInternalServerError, long), checkerdef.StatusWarning},
		{"503 empty", reply(http.StatusServiceUnavailable, ""), checkerdef.StatusWarning},
		{"500 empty error", reply(http.StatusInternalServerError, `{"error":{}}`), checkerdef.StatusWarning},
		{"redirect", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://elsewhere.invalid/")
			w.WriteHeader(http.StatusFound)
		}, checkerdef.StatusWarning},
		{"html", reply(http.StatusOK, "<html>hello</html>"), checkerdef.StatusWarning},
		{"null", reply(http.StatusOK, "null"), checkerdef.StatusWarning},
		{"unexpected object", reply(http.StatusOK, `{"foo":1}`), checkerdef.StatusWarning},
		{"empty threat", reply(http.StatusOK, `{"threat":{}}`), checkerdef.StatusWarning},
		{"oversized", reply(http.StatusOK, strings.Repeat(" ", maxResponseBytes+2)), checkerdef.StatusWarning},
		{"truncated", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("{"))
		}, checkerdef.StatusWarning},
		{"timeout", func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}, checkerdef.StatusWarning},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			_, base := newRecorder(t, tc.handler)
			cfg := webRiskConfig()
			cfg.Timeout = 200 * time.Millisecond

			result := run(t.Context(), t, &ReputationChecker{webRiskURL: base}, cfg)
			r.Equal(tc.want, result.Status, "%v", result.Output)
			r.NotEmpty(result.Output[checkerdef.OutputKeyError])
			text, ok := result.Output[checkerdef.OutputKeyError].(string)
			r.True(ok)
			r.Less(len(text), 500)
		})
	}
}

func TestWebRiskConnectionRefused(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	r.NoError(err)

	base := "http://" + listener.Addr().String()
	r.NoError(listener.Close())

	result := run(t.Context(), t, &ReputationChecker{webRiskURL: base}, webRiskConfig())
	r.Equal(checkerdef.StatusWarning, result.Status)
}

// A key that cannot be put in a header must not surface in the error.
func TestInvalidHeaderKeyStaysOut(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_, base := newRecorder(t, reply(http.StatusOK, "{}"))
	cfg := webRiskConfig()
	cfg.APIKey = testKey + "\n"

	result := run(t.Context(), t, &ReputationChecker{webRiskURL: base}, cfg)
	r.Equal(checkerdef.StatusWarning, result.Status)
}

func TestBadBaseURL(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	result := run(t.Context(), t, &ReputationChecker{webRiskURL: "http://[::1"}, webRiskConfig())
	r.Equal(checkerdef.StatusWarning, result.Status)
}

//nolint:paralleltest // sets the global user agent
func TestUserAgentAndDefaults(t *testing.T) {
	r := require.New(t)

	previous := version.UserAgent
	version.UserAgent = "SolidPing-test"

	t.Cleanup(func() { version.UserAgent = previous })

	rec, base := newRecorder(t, reply(http.StatusOK, "{}"))
	run(t.Context(), t, &ReputationChecker{webRiskURL: base}, webRiskConfig())
	r.Equal("SolidPing-test", rec.requests[0].Header.Get("User-Agent"))

	r.Equal(defaultWebRiskURL, orDefault("", defaultWebRiskURL))
	r.Equal(checkerdef.CheckTypeReputation, (&ReputationChecker{}).Type())

	_, err := (&ReputationChecker{}).Execute(t.Context(), nil)
	r.Error(err)
}

// The egress guard applies to the lookup.
func TestEgressGuard(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	rec, base := newRecorder(t, reply(http.StatusOK, "{}"))
	enforcing := egress.WithGuard(t.Context(), egress.New(false))

	for _, provider := range []string{checkconfig.ProviderGoogleWebRisk, checkconfig.ProviderVirusTotal} {
		cfg := webRiskConfig()
		cfg.Provider = provider

		result := run(enforcing, t, &ReputationChecker{webRiskURL: base, virusTotalURL: base}, cfg)
		r.Equal(checkerdef.StatusWarning, result.Status)
		r.Contains(result.Output[checkerdef.OutputKeyError], egress.EnvAllowPrivate)
	}

	r.Zero(rec.count())
}

func virusTotalReport(malicious, suspicious int, analyzed time.Time) string {
	date := int64(0)
	if !analyzed.IsZero() {
		date = analyzed.Unix()
	}

	return fmt.Sprintf(`{"data":{"attributes":{"last_analysis_date":%d,"last_analysis_stats":`+
		`{"malicious":%d,"suspicious":%d,"harmless":%d,"undetected":0}}}}`,
		date, malicious, suspicious, 90-malicious-suspicious)
}

// virusTotalServer answers the report with getCode/getBody and the new
// analysis requests with postCode.
func virusTotalServer(t *testing.T, getCode int, getBody string, postCode int) (*recorder, string) {
	t.Helper()

	return newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(postCode)
			_, _ = w.Write([]byte(`{"error":{"code":"ForbiddenError","message":"no ` + testKey + `"}}`))

			return
		}

		w.WriteHeader(getCode)
		_, _ = w.Write([]byte(getBody))
	})
}

func virusTotalConfig(minDetections int) *ReputationConfig {
	return &ReputationConfig{
		URL: "https://acme.com/", Provider: checkconfig.ProviderVirusTotal,
		APIKey: testKey, MinDetections: minDetections,
	}
}

func assertNoGoogleWording(t *testing.T, result *checkerdef.Result) {
	t.Helper()

	text := fmt.Sprint(result.Output)
	require.NotContains(t, text, "Google")
	require.NotContains(t, text, advisoryURL)
}

func TestVirusTotalVerdicts(t *testing.T) {
	t.Parallel()

	fresh := time.Now().Add(-time.Hour)
	cases := []struct {
		name                  string
		malicious, suspicious int
		min                   int
		want                  checkerdef.Status
		message               string
	}{
		{"clean", 0, 0, 0, checkerdef.StatusUp, "none of 90 VirusTotal engines flags acme.com"},
		{"down", 4, 0, 0, checkerdef.StatusDown, "acme.com may be unsafe: 4 of 90 VirusTotal engines flag it."},
		{"exactly min", 2, 0, 0, checkerdef.StatusDown, "acme.com may be unsafe: 2 of 90 VirusTotal engines flag it."},
		{"one engine", 1, 0, 0, checkerdef.StatusWarning, "acme.com may be unsafe: 1 of 90 VirusTotal engines flag it."},
		{
			"one engine at min 1", 1, 0, 1, checkerdef.StatusDown,
			"acme.com may be unsafe: 1 of 90 VirusTotal engines flag it.",
		},
		{
			"suspicious only", 0, 3, 0, checkerdef.StatusWarning,
			"acme.com may be unsafe: 3 of 90 VirusTotal engines find it suspicious.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			rec, base := virusTotalServer(t, http.StatusOK,
				virusTotalReport(tc.malicious, tc.suspicious, fresh), http.StatusOK)

			result := run(t.Context(), t, &ReputationChecker{virusTotalURL: base}, virusTotalConfig(tc.min))
			r.Equal(tc.want, result.Status)
			r.Equal(tc.message, result.Output[checkerdef.OutputKeyMessage])
			r.Equal(tc.malicious, result.Output[outputKeyMalicious])
			r.Equal(tc.suspicious, result.Output[outputKeySuspicious])
			r.Equal(90, result.Output[outputKeyEnginesTotal])
			r.NotEmpty(result.Output[outputKeyAnalysisDate])
			assertNoGoogleWording(t, result)

			// A fresh analysis makes one request.
			r.Equal(1, rec.count())

			identifier := base64.RawURLEncoding.EncodeToString([]byte("https://acme.com/"))
			r.Equal("/api/v3/urls/"+identifier, rec.requests[0].URL.Path)
			r.Equal(testKey, rec.requests[0].Header.Get(headerVirusTotalKey)) //nolint:canonicalheader // as sent
			r.NotContains(rec.requests[0].URL.String(), testKey)
			r.Equal("https://www.virustotal.com/gui/url/"+identifier, result.Output[outputKeyReportURL])
		})
	}
}

func TestVirusTotalNewAnalysis(t *testing.T) {
	t.Parallel()

	old := virusTotalReport(0, 0, time.Now().Add(-48*time.Hour))
	cases := []struct {
		name     string
		getCode  int
		getBody  string
		postCode int
		want     checkerdef.Status
		message  string
		refresh  string
	}{
		{"old", 200, old, 200, checkerdef.StatusUp, "none of 90", "requested"},
		{"old, refused", 200, old, 403, checkerdef.StatusUp, "none of 90", "refused"},
		{"404", 404, "", 200, checkerdef.StatusWarning, "first analysis requested", "requested"},
		{"404, refused", 404, "", 429, checkerdef.StatusWarning, "asking for one failed", "refused"},
		{
			"no date", 200, virusTotalReport(0, 0, time.Time{}), 200,
			checkerdef.StatusWarning, "first analysis requested", "requested",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			rec, base := virusTotalServer(t, tc.getCode, tc.getBody, tc.postCode)

			result := run(t.Context(), t, &ReputationChecker{virusTotalURL: base}, virusTotalConfig(0))
			r.Equal(tc.want, result.Status)
			r.Contains(result.Output[checkerdef.OutputKeyMessage], tc.message)
			r.Contains(result.Output[outputKeyRefresh], tc.refresh)
			r.Equal(2, rec.count())
			r.Equal(http.MethodPost, rec.requests[1].Method)
			assertNoGoogleWording(t, result)

			if tc.getCode == http.StatusOK && tc.name != "no date" {
				r.True(strings.HasSuffix(rec.requests[1].URL.Path, "/analyse")) //nolint:misspell // VirusTotal path
			} else {
				r.Equal("/api/v3/urls", rec.requests[1].URL.Path)
				r.Equal("url=https%3A%2F%2Facme.com%2F", rec.forms[1])
			}
		})
	}
}

// A new analysis request that fails on the network is noted, no more.
func TestVirusTotalNewAnalysisNetworkFailure(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_, base := newRecorder(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			panic(http.ErrAbortHandler)
		}

		_, _ = w.Write([]byte(virusTotalReport(0, 0, time.Now().Add(-48*time.Hour))))
	})

	result := run(t.Context(), t, &ReputationChecker{virusTotalURL: base}, virusTotalConfig(0))
	r.Equal(checkerdef.StatusUp, result.Status)
	r.Contains(result.Output[outputKeyRefresh], "request failed")
}

func TestVirusTotalFailures(t *testing.T) {
	t.Parallel()

	body := `{"error":{"code":"WrongCredentialsError","message":"` + testKey + ` is wrong"}}`
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    checkerdef.Status
	}{
		{"401", reply(401, body), checkerdef.StatusError},
		{"403", reply(403, body), checkerdef.StatusError},
		{"400", reply(400, body), checkerdef.StatusWarning},
		{"429", reply(429, body), checkerdef.StatusWarning},
		{"500", reply(500, body), checkerdef.StatusWarning},
		{"html", reply(200, "<html>"), checkerdef.StatusWarning},
		{"no stats", reply(200, "{}"), checkerdef.StatusWarning},
		{"oversized", reply(200, strings.Repeat(" ", maxResponseBytes+2)), checkerdef.StatusWarning},
		{"timeout", func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}, checkerdef.StatusWarning},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			rec, base := newRecorder(t, tc.handler)
			cfg := virusTotalConfig(0)
			cfg.Timeout = 200 * time.Millisecond

			result := run(t.Context(), t, &ReputationChecker{virusTotalURL: base}, cfg)
			r.Equal(tc.want, result.Status, "%v", result.Output)
			r.Equal(1, rec.count())
			assertNoGoogleWording(t, result)
		})
	}

	t.Run("refused connection", func(t *testing.T) {
		t.Parallel()

		result := run(t.Context(), t, &ReputationChecker{virusTotalURL: "http://127.0.0.1:1"}, virusTotalConfig(0))
		require.Equal(t, checkerdef.StatusWarning, result.Status)
	})
}

func TestValidateAndMask(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	spec := &checkerdef.CheckSpec{Config: map[string]any{"url": "acme.com", "apiKey": "k"}}
	r.NoError((&ReputationChecker{}).Validate(spec))
	r.Equal("acme.com reputation", spec.Name)

	// Without a key there is nothing to mask.
	l := &lookup{cfg: &ReputationConfig{}}
	r.Equal("text", l.mask("text"))
}
