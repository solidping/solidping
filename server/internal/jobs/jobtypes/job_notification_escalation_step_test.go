package jobtypes

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// TestNotificationPayload_FromEscalationStep covers issue #2037: the payload
// built from the job a step queued says that a step sent it, which is what
// makes PagerDuty page. The check's own escalation event says the opposite.
func TestNotificationPayload_FromEscalationStep(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	env := newEscEnv(t)

	conn := models.NewIntegration(env.org.UID, models.ConnectionTypePagerduty, "pd")
	conn.Enabled = true
	r.NoError(env.db.CreateChannel(t.Context(), conn))

	env.runStep(t, &models.EscalationPolicyTarget{
		UID: "target-pd", TargetType: models.EscalationTargetConnection, TargetUID: &conn.UID,
	})

	var job models.Job

	r.NoError(env.db.DB().NewSelect().Model(&job).
		Where("type = ?", string(jobdef.JobTypeNotification)).Scan(t.Context()))

	raw, err := json.Marshal(job.Config)
	r.NoError(err)

	var cfg NotificationJobConfig

	r.NoError(json.Unmarshal(raw, &cfg))

	check, err := env.db.GetCheck(t.Context(), env.org.UID, env.incident.CheckUID)
	r.NoError(err)

	fromStep := func(cfg NotificationJobConfig) bool {
		run := &NotificationJobRun{config: cfg}

		return run.buildPayload(
			t.Context(), env.jctx, env.jctx.Logger, conn, env.incident, check, false).FromEscalationStep
	}

	r.True(fromStep(cfg))

	cfg.StepUID = ""
	r.False(fromStep(cfg))
}
