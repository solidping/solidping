package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/errorreport/errorreporttest"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/handlers/jobs"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
)

var errJobsTable = errors.New(`relation "jobs" at 10.0.0.7 does not exist`)

type failingJobs struct{ jobsvc.Service }

func (failingJobs) CreateJob(
	context.Context, string, string, json.RawMessage, *jobsvc.JobOptions,
) (*models.Job, error) {
	return nil, errJobsTable
}

func (failingJobs) ListJobs(context.Context, string, jobsvc.ListJobsOptions) ([]*models.Job, error) {
	return nil, errJobsTable
}

// The job routes have their own error envelope: their 500 must not hold the text
// of the error either, and the error must still be reported.
func TestInternalErrorTextIsNotReturned(t *testing.T) {
	t.Parallel()

	handler := jobs.NewHandler(failingJobs{})

	cases := []struct {
		name, method, body string
		call               func(http.ResponseWriter, *http.Request) error
	}{
		{"list", http.MethodGet, "", handler.ListJobs},
		{"create", http.MethodPost, `{"type":"sleep","config":{"duration":1}}`, handler.CreateJob},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)

			hub, transport, err := errorreporttest.NewHub(t)
			r.NoError(err)

			ctx := context.WithValue(sentry.SetHubOnContext(t.Context(), hub),
				base.ContextKeyOrganization, models.NewOrganization("acme", "Acme"))
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, tc.method, "/api/v1/orgs/acme/jobs", strings.NewReader(tc.body))

			r.NoError(tc.call(rec, req))
			r.Equal(http.StatusInternalServerError, rec.Code)
			r.JSONEq(`{"error":{"code":"INTERNAL_ERROR","title":"Internal server error",`+
				`"message":"Internal server error","status":500}}`, rec.Body.String())
			r.Equal(1, transport.Len())
		})
	}
}
