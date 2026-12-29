package workers_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	workers "github.com/fclairamb/solidping/server/internal/handlers/workers"
)

// An up nobody judged is an error: the agent is too old to know the check's
// result script (spec 2026-12-29-01).
func TestRecordResultFromAnAgentWithoutResultScripts(t *testing.T) {
	t.Parallel()

	marked := map[string]any{checkerdef.OutputKeyResultScript: map[string]any{"status": "up"}}

	tests := []struct {
		name       string
		status     models.ResultStatus
		output     map[string]any
		startedAgo time.Duration
		notAProbe  bool
		want       models.ResultStatus
	}{
		{name: "not judged", status: models.ResultStatusUp, want: models.ResultStatusError},
		{name: "judged", status: models.ResultStatusUp, output: marked, want: models.ResultStatusUp},
		{name: "already down", status: models.ResultStatusDown, want: models.ResultStatusDown},
		{
			name: "started before the last edit", status: models.ResultStatusUp, startedAgo: time.Hour,
			want: models.ResultStatusUp,
		},
		{name: "not a probe", status: models.ResultStatusUp, notAProbe: true, want: models.ResultStatusUp},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			env, check := invertedRecordEnv(t, false)

			started := time.Now().Add(time.Second - tt.startedAgo)
			job := &models.CheckJob{
				UID: "job-script", OrganizationUID: env.org.UID, CheckUID: check.UID, Check: check,
				Config: models.JSONMap{checkerdef.ResultScriptConfigKey: "return true;"},
			}

			r.NoError(env.svc.RecordResult(t.Context(), job, &workers.SubmitResultRequest{
				Status: int(tt.status), Output: tt.output, FromProbe: !tt.notAProbe, ExecStart: &started,
			}))

			rows, err := env.dbSvc.GetLastResultForChecks(t.Context(), env.org.UID, []string{check.UID})
			r.NoError(err)
			r.Equal(int(tt.want), *rows[check.UID].Status)

			if tt.want == models.ResultStatusError {
				r.Contains(rows[check.UID].Output["error"], "too old")
			}
		})
	}
}
