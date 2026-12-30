package incidents_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func (s *failureSnapshotSetup) agent(t *testing.T, name string) *models.Agent {
	t.Helper()

	agent := models.NewAgent(s.org.UID, "@home", name,
		"ed-"+uuid.NewString(), "age1-"+uuid.NewString(), uuid.NewString())
	_, err := s.dbSvc.DB().NewInsert().Model(agent).Exec(t.Context())
	require.NoError(t, err)

	return agent
}

func (s *failureSnapshotSetup) agentResult(agent *models.Agent, errMsg string) *models.Result {
	result := downResult(s.org.UID, s.check.UID, errMsg)
	region, workerUID := "@home", agent.UID
	result.Region, result.WorkerUID = &region, &workerUID

	return result
}

func TestIncident_SnapshotsCarryTheAgentOfTheirOwnRun(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	s := newFailureSnapshotSetup(t)
	first, second := s.agent(t, "agent-a"), s.agent(t, "agent-b")

	r.NoError(s.svc.CreateIncidentForTest(ctx, s.check, s.agentResult(first, "no such host")))

	inc, err := s.dbSvc.FindActiveIncidentByCheckUID(ctx, s.check.UID)
	r.NoError(err)
	snapshot, ok := inc.Details["first_result"].(map[string]any)
	r.True(ok)
	r.Equal(first.UID, snapshot["agentUid"])
	r.Equal("agent-a", snapshot["agentName"])

	resolved, resolvedAt := models.IncidentStateResolved, time.Now()
	r.NoError(s.dbSvc.UpdateIncident(ctx, inc.UID,
		&models.IncidentUpdate{State: &resolved, ResolvedAt: &resolvedAt}))
	r.NoError(s.svc.CreateOrReopenIncidentForTest(ctx, s.check, s.agentResult(second, "again")))

	reopened, err := s.dbSvc.GetIncident(ctx, s.org.UID, inc.UID)
	r.NoError(err)
	last, ok := reopened.Details["last_failure"].(map[string]any)
	r.True(ok)
	r.Equal(second.UID, last["agentUid"])
	r.Equal("agent-b", last["agentName"])

	snapshot, ok = reopened.Details["first_result"].(map[string]any)
	r.True(ok)
	r.Equal("agent-a", snapshot["agentName"], "the first result keeps its own agent")
}

func TestIncident_CloudResultHasNoAgent(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	s := newFailureSnapshotSetup(t)

	result := downResult(s.org.UID, s.check.UID, "down")
	workerUID := uuid.NewString()
	result.WorkerUID = &workerUID
	r.NoError(s.svc.CreateIncidentForTest(ctx, s.check, result))

	inc, err := s.dbSvc.FindActiveIncidentByCheckUID(ctx, s.check.UID)
	r.NoError(err)
	snapshot, ok := inc.Details["first_result"].(map[string]any)
	r.True(ok)
	r.NotContains(snapshot, "agentUid")
	r.NotContains(snapshot, "agentName")
}

func TestIncident_OpensWhenTheAgentLookupFails(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	s := newFailureSnapshotSetup(t)
	agent := s.agent(t, "agent-a")

	_, err := s.dbSvc.DB().ExecContext(ctx, "ALTER TABLE agents RENAME TO agents_gone")
	r.NoError(err)

	r.NoError(s.svc.CreateIncidentForTest(ctx, s.check, s.agentResult(agent, "no such host")))

	inc, err := s.dbSvc.FindActiveIncidentByCheckUID(ctx, s.check.UID)
	r.NoError(err)
	snapshot, ok := inc.Details["first_result"].(map[string]any)
	r.True(ok)
	r.Equal("@home", snapshot["region"])
	r.NotContains(snapshot, "agentName")
}
