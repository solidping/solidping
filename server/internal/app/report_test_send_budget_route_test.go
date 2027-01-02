package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// TestReportTestSendBudgetRoute pins spec 2027-01-02-08: a member cannot have
// the server mail an outside address at will.
func TestReportTestSendBudgetRoute(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, row := newReportRecipientsEnv(t)
	token := env.jwts[models.MemberRoleUser]

	send := func(body string) (int, string, base.ErrorCode) {
		resp := env.do(http.MethodPost, "/api/v1/orgs/"+env.orgSlug+"/report-schedules/"+row.UID+"/test",
			token, "application/json", strings.NewReader(body))
		defer func() { _ = resp.Body.Close() }()

		var answer struct {
			Code base.ErrorCode `json:"code"`
		}

		r.NoError(json.NewDecoder(resp.Body).Decode(&answer))

		return resp.StatusCode, resp.Header.Get("Retry-After"), answer.Code
	}

	outside := `{"recipient":"` + reportRecipientOne + `"}`

	for range 3 {
		status, _, _ := send(outside)
		r.Equal(http.StatusAccepted, status)
	}

	status, retryAfter, code := send(outside)
	r.Equal(http.StatusTooManyRequests, status)
	r.Equal(base.ErrorCodeRateLimited, code)

	seconds, err := strconv.Atoi(retryAfter)
	r.NoError(err)
	r.Positive(seconds)
	r.LessOrEqual(seconds, 3600)

	// The caller's own address, by default or typed, goes on past 3.
	for range 2 {
		for _, body := range []string{`{}`, `{"recipient":"User@members-route.example"}`} {
			status, _, _ := send(body)
			r.Equal(http.StatusAccepted, status)
		}
	}

	var jobs struct {
		Data []models.Job `json:"data"`
	}

	listed, _, body := env.getJSON("/api/v1/orgs/"+env.orgSlug+"/jobs", token, &jobs)
	r.Equal(http.StatusOK, listed, body)

	queued := 0

	for i := range jobs.Data {
		if jobs.Data[i].Type == string(jobdef.JobTypeReportTestSend) {
			queued++
		}
	}

	r.Equal(7, queued, "the refused test queued no job")
}
