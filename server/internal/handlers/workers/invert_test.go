package workers_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	workers "github.com/fclairamb/solidping/server/internal/handlers/workers"
)

// invertedRecordEnv builds the minimal world for a RecordResult inversion
// test: an org, one check (inverted or not) and the workers service from
// newSubmitEnv.
func invertedRecordEnv(t *testing.T, inverted bool) (*submitEnv, *models.Check) {
	t.Helper()

	env := newSubmitEnv(t)
	ctx := t.Context()

	check := models.NewCheck(env.org.UID, "acme-agent", "http")
	check.Inverted = inverted
	require.NoError(t, env.dbSvc.CreateCheck(ctx, check))

	return env, check
}

// TestRecordResultInvertsAgentResult: a deported agent reports the RAW
// verdict; the flip happens server-side at save. With the check attached to
// the claimed job the row lands `down`, stamped and worded (issue #1732).
func TestRecordResultInvertsAgentResult(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, check := invertedRecordEnv(t, true)

	job := &models.CheckJob{
		UID:             "job-inv-attached",
		OrganizationUID: env.org.UID,
		CheckUID:        check.UID,
		Check:           check,
	}
	req := &workers.SubmitResultRequest{
		Status:   int(models.ResultStatusUp),
		Duration: 12,
		Output:   map[string]any{"error": "probe ok", "message": "all good"},
	}

	r.NoError(env.svc.RecordResult(t.Context(), job, req))

	results, err := env.dbSvc.GetLastResultForChecks(t.Context(), env.org.UID, []string{check.UID})
	r.NoError(err)
	row := results[check.UID]
	r.Equal(int(models.ResultStatusDown), *row.Status)
	r.Equal(true, row.Output["inverted"])
	r.Equal("up", row.Output["original_status"])
	r.Equal("probe ok", row.Output["original_error"])
	r.Equal("Expected the check to fail, but it succeeded", row.Output["error"])
	r.Equal("Expected the check to fail, but it succeeded", row.Output["message"])
}

// TestRecordResultFetchesCheckWhenNotAttached: same flip with no attached
// check — RecordResult fetches it pre-save (issue #1732).
func TestRecordResultFetchesCheckWhenNotAttached(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, check := invertedRecordEnv(t, true)

	job := &models.CheckJob{
		UID:             "job-inv-fallback",
		OrganizationUID: env.org.UID,
		CheckUID:        check.UID,
		Check:           nil,
	}
	req := &workers.SubmitResultRequest{
		Status:   int(models.ResultStatusUp),
		Duration: 12,
		Output:   map[string]any{"message": "all good"},
	}

	r.NoError(env.svc.RecordResult(t.Context(), job, req))

	results, err := env.dbSvc.GetLastResultForChecks(t.Context(), env.org.UID, []string{check.UID})
	r.NoError(err)
	row := results[check.UID]
	r.Equal(int(models.ResultStatusDown), *row.Status)
	r.Equal("Expected the check to fail, but it succeeded", row.Output["message"])
}

// TestRecordResultNonInvertedUnchanged: positive control.
func TestRecordResultNonInvertedUnchanged(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, check := invertedRecordEnv(t, false)

	job := &models.CheckJob{
		UID:             "job-inv-plain",
		OrganizationUID: env.org.UID,
		CheckUID:        check.UID,
		Check:           check,
	}
	req := &workers.SubmitResultRequest{
		Status:   int(models.ResultStatusUp),
		Duration: 12,
		Output:   map[string]any{"message": "all good"},
	}

	r.NoError(env.svc.RecordResult(t.Context(), job, req))

	results, err := env.dbSvc.GetLastResultForChecks(t.Context(), env.org.UID, []string{check.UID})
	r.NoError(err)
	row := results[check.UID]
	r.Equal(int(models.ResultStatusUp), *row.Status)
	r.Equal(models.JSONMap{"message": "all good"}, row.Output)
}

// TestRecordResultHidesInternalErrors: an agent of any version may send the
// text of a Go error; the stored result says it in plain words.
func TestRecordResultHidesInternalErrors(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, check := invertedRecordEnv(t, false)

	r.NoError(env.svc.RecordResult(t.Context(), &models.CheckJob{
		UID:             "job-plain-error",
		OrganizationUID: env.org.UID,
		CheckUID:        check.UID,
		Check:           check,
	}, &workers.SubmitResultRequest{
		Status: int(models.ResultStatusDown),
		Output: map[string]any{"error": context.DeadlineExceeded.Error()},
	}))

	results, err := env.dbSvc.GetLastResultForChecks(t.Context(), env.org.UID, []string{check.UID})
	r.NoError(err)
	r.Equal("the check timed out", results[check.UID].Output["error"])
}

// TestRecordResultInvertedTimeoutKeepsRawRequestStatus: ApplyInverted must not
// rewrite the request's status — releaseLease's TimedOut flag and
// listingtask.AfterResult read the raw verdict (issue #1732 review).
func TestRecordResultInvertedTimeoutKeepsRawRequestStatus(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	env, check := invertedRecordEnv(t, true)

	job := &models.CheckJob{
		UID:             "job-inv-timeout",
		OrganizationUID: env.org.UID,
		CheckUID:        check.UID,
		Check:           check,
	}
	req := &workers.SubmitResultRequest{
		Status:   int(models.ResultStatusTimeout),
		Duration: 12,
		Output:   map[string]any{"error": "timed out"},
	}

	r.NoError(env.svc.RecordResult(t.Context(), job, req))
	r.Equal(int(models.ResultStatusTimeout), req.Status)
	r.Equal(map[string]any{"error": "timed out"}, req.Output)

	results, err := env.dbSvc.GetLastResultForChecks(t.Context(), env.org.UID, []string{check.UID})
	r.NoError(err)
	row := results[check.UID]
	r.Equal(int(models.ResultStatusUp), *row.Status)
	r.Equal("timeout", row.Output["original_status"])
}
