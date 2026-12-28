package agentws_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/agentws"
)

// chooseAgent runs a check on one agent, as the checks API does.
func (e *env) chooseAgent(check *models.Check, agentUID string) {
	e.t.Helper()

	require.NoError(e.t, e.dbSvc.UpdateCheck(e.t.Context(), check.UID, &models.CheckUpdate{AgentUID: &agentUID}))

	_, err := e.dbSvc.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("agent_uid = ?", agentUID).Where("check_uid = ?", check.UID).Exec(e.t.Context())
	require.NoError(e.t, err)
}

func claimedJobs(t *testing.T, conn *websocket.Conn, id string) []agentcrypto.AgentJob {
	t.Helper()

	frame := roundTrip(t, conn, agentcrypto.ClientFrame{Type: agentcrypto.MsgTypeClaim, ID: id, MaxJobs: 10})
	require.Equal(t, agentcrypto.MsgTypeJobs, frame.Type)

	return frame.Jobs
}

// Two agents in one location: a check with an agent only runs there, and the
// result of the other agent for it is refused.
func TestCheckRunsOnItsAgentOnly(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)

	umbrel, _, umbrelHello := e.enroll(e.mintToken(), "umbrel")
	nas, _, _ := e.enroll(e.mintToken(), "nas")

	pinned := e.createCheck("containers", []string{testRegion})
	e.chooseAgent(pinned, umbrelHello.AgentUID)
	shared := e.createCheck("network", []string{testRegion})

	jobs := claimedJobs(t, nas, "c1")
	r.Len(jobs, 1)
	r.Equal(shared.UID, jobs[0].CheckUID)

	jobs = claimedJobs(t, umbrel, "c2")
	r.Len(jobs, 1)
	r.Equal(pinned.UID, jobs[0].CheckUID)

	refused := roundTrip(t, nas, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "r1", JobUID: jobs[0].UID, Status: int(models.ResultStatusDown),
	})
	r.Equal(agentcrypto.MsgTypeError, refused.Type)
	r.Equal("CONFLICT", refused.Code)

	ack := roundTrip(t, umbrel, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "r2", JobUID: jobs[0].UID, Status: int(models.ResultStatusUp),
	})
	r.Equal(agentcrypto.MsgTypeAck, ack.Type)
}

// The agent changes during a run: the late result is dropped, and the new
// agent runs the check once the lease ends. A normal race: nothing is logged as
// a refused result.
func TestAgentChangedDuringARun(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	logs := &logRecorder{}
	e := newEnvConfigured(t, nil, func(h *agentws.Handler) { h.SetLogger(slog.New(logs)) })
	ctx := t.Context()

	umbrel, _, umbrelHello := e.enroll(e.mintToken(), "umbrel")
	nas, _, nasHello := e.enroll(e.mintToken(), "nas")

	check := e.createCheck("containers", []string{testRegion})
	e.chooseAgent(check, umbrelHello.AgentUID)

	jobs := claimedJobs(t, umbrel, "c1")
	r.Len(jobs, 1)

	e.chooseAgent(check, nasHello.AgentUID)
	r.Empty(claimedJobs(t, nas, "c2"), "the lease of the run in flight still holds")

	before := len(logs.dump())
	late := roundTrip(t, umbrel, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "r1", JobUID: jobs[0].UID, Status: int(models.ResultStatusDown),
	})
	r.Equal(agentcrypto.MsgTypeError, late.Type)
	r.Equal("CONFLICT", late.Code)
	r.Len(logs.messages("agent result dropped: the check now runs on another agent"), 1)
	r.Empty(logs.messages(logResultRejected))

	for _, line := range logs.dump()[before:] {
		r.NotContains(line, " WARN ")
		r.NotContains(line, " ERROR ")
	}

	results, err := e.dbSvc.DB().NewSelect().Model((*models.Result)(nil)).
		Where("check_uid = ?", check.UID).Where("worker_uid IS NOT NULL").Count(ctx)
	r.NoError(err)
	r.Zero(results, "the late result is not recorded")

	_, err = e.dbSvc.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("lease_expires_at = ?", time.Now().Add(-time.Second)).Where("check_uid = ?", check.UID).Exec(ctx)
	r.NoError(err)

	jobs = claimedJobs(t, nas, "c3")
	r.Len(jobs, 1)
	r.Equal(check.UID, jobs[0].CheckUID)
}
