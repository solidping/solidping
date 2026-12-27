package checks_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// degradedRefusals is every way a request can be refused on its
// degraded-detection fields, against a check that runs under the defaults
// (5 of 60 failures, 3 of 6 slow probes).
func degradedRefusals() []struct{ name, fields, message string } {
	return []struct{ name, fields, message string }{
		{"slowAuto with a threshold", `"slowAuto":true,"slowThresholdMs":900`, "slowAuto: cannot be true together"},
		{"negative value", `"slowThresholdMs":-1`, "slowThresholdMs: must be >= 0"},
		{"window too large", `"degradedFailuresWindow":1001`, "degradedFailuresWindow: must be <= 1000"},
		{"M above the window", `"degradedSlow":7`, "degradedSlow: 7 exceeds the effective window of 6"},
		{"window below M", `"degradedSlowWindow":2`, "degradedSlowWindow: 2 is below the effective M of 3"},
	}
}

// TestDegradedRefusalsAreValidationErrors pins the HTTP answer to a refused
// degraded-detection field: these errors used to miss the handler's mapping and
// come back as a 500 INTERNAL_ERROR.
func TestDegradedRefusalsAreValidationErrors(t *testing.T) {
	t.Parallel()

	const (
		checksPath = "/orgs/acme/checks"
		newCheck   = `"type":"http","config":{"url":"https://example.com"}`
	)

	router := newFullChecksRouter(t)

	rec := checksCall(t, router, http.MethodPost, checksPath, `{"name":"Site","slug":"site",`+newCheck+`}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	doors := []struct{ name, method, path, prefix string }{
		{"create", http.MethodPost, checksPath, newCheck + ","},
		{"update", http.MethodPatch, checksPath + "/site", ""},
		{"upsert a new check", http.MethodPut, checksPath + "/by-slug/fresh", newCheck + ","},
		{"upsert an existing check", http.MethodPut, checksPath + "/by-slug/site", newCheck + ","},
	}

	for _, door := range doors {
		for _, refusal := range degradedRefusals() {
			t.Run(door.name+"/"+refusal.name, func(t *testing.T) {
				t.Parallel()
				r := require.New(t)

				rec := checksCall(t, router, door.method, door.path, "{"+door.prefix+refusal.fields+"}")
				r.Equal(http.StatusBadRequest, rec.Code, rec.Body.String())

				var body struct {
					Title string `json:"title"`
					Code  string `json:"code"`
				}
				r.NoError(json.Unmarshal(rec.Body.Bytes(), &body))
				r.Equal(string(base.ErrorCodeValidationError), body.Code)
				r.Contains(body.Title, refusal.message)
			})
		}
	}
}

// TestDegradedRefusalsInDocuments: import and apply answer 200 and report the
// refusal on the entry it concerns, without writing the check.
func TestDegradedRefusalsInDocuments(t *testing.T) {
	t.Parallel()

	for _, door := range []string{"import", "apply"} {
		for _, refusal := range degradedRefusals() {
			t.Run(door+"/"+refusal.name, func(t *testing.T) {
				t.Parallel()
				r := require.New(t)
				router := newFullChecksRouter(t)

				rec := checksCall(t, router, http.MethodPost, "/orgs/acme/checks/"+door,
					`{"version":1,"checks":[{"name":"Site","slug":"site","type":"http","period":"00:01:00",`+
						`"config":{"url":"https://example.com"},`+refusal.fields+`}]}`)
				r.Equal(http.StatusOK, rec.Code, rec.Body.String())

				var body struct {
					Errors []struct {
						Slug  string `json:"slug"`
						Error string `json:"error"`
					} `json:"errors"`
				}
				r.NoError(json.Unmarshal(rec.Body.Bytes(), &body))
				r.Len(body.Errors, 1, rec.Body.String())
				r.Equal("site", body.Errors[0].Slug)
				r.Contains(body.Errors[0].Error, refusal.message)

				rec = checksCall(t, router, http.MethodGet, "/orgs/acme/checks/site", "")
				r.Equal(http.StatusNotFound, rec.Code, rec.Body.String())
			})
		}
	}
}
