package agentws_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestAgentStartIsStored: the uptime and the start reason of a description land
// on the agent's workers row as a start time, next to its pool. What a
// description does not say, or says wrong, is forgotten.
func TestAgentStartIsStored(t *testing.T) {
	t.Parallel()

	day := new(int64(24 * 3600))

	for _, tt := range []struct {
		name       string
		uptime     *int64
		reason     string
		wantStart  bool
		wantReason *string
	}{
		{"both", day, models.StartReasonCrash, true, new(models.StartReasonCrash)},
		{"just started", new(int64(0)), models.StartReasonPowerOn, true, new(models.StartReasonPowerOn)},
		{"no reason", day, "", true, nil},
		{"a reason nobody knows", day, "bored", true, nil},
		{"neither", nil, "", false, nil},
		{"a reason without uptime", nil, models.StartReasonCrash, false, nil},
		{"a negative uptime", new(int64(-1)), models.StartReasonCrash, false, nil},
		{"an impossible uptime", new(int64(1) << 62), models.StartReasonCrash, false, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			e := newEnv(t)
			board := e.newDevice()
			board.approve(time.Now().Add(time.Hour))

			status, resp := board.enroll()
			r.Equal(http.StatusOK, status)

			// What a previous start left.
			describeStart(t, board.connect(resp.AgentUID), new(int64(60)), models.StartReasonUpdate)
			r.Equal(new(models.StartReasonUpdate), workerRow(t, e, resp.AgentUID).StartReason)

			describeStart(t, board.connect(resp.AgentUID), tt.uptime, tt.reason)

			worker := workerRow(t, e, resp.AgentUID)
			r.Equal(new(4), worker.PoolSize)
			r.Equal(tt.wantReason, worker.StartReason)

			if !tt.wantStart {
				r.Nil(worker.StartedAt)

				return
			}

			r.NotNil(worker.StartedAt)
			r.WithinDuration(time.Now().Add(-time.Duration(*tt.uptime)*time.Second), *worker.StartedAt, time.Minute)
		})
	}
}

// TestAgentStartOfAnOlderVersionIsForgotten: a SolidPing agent back on a version
// that sends no description does not keep the start of the newer one.
func TestAgentStartOfAnOlderVersionIsForgotten(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	drainOnCleanup(t, e)

	conn, identity, enrolled := e.enroll(e.mintToken(), "dc1-start")
	r.NoError(wsjson.Write(t.Context(), conn, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeDescribe, Software: models.SoftwareSolidPing, Version: "0.79.0",
		CheckTypes: []string{"http"}, Capabilities: []string{}, UptimeSeconds: new(int64(60)),
	}))
	claimJobs(t, conn, agentcrypto.ClientFrame{})
	r.NotNil(workerRow(t, e, enrolled.AgentUID).StartedAt)

	older, _ := e.reconnect(identity, enrolled.AgentUID)
	claimJobs(t, older, agentcrypto.ClientFrame{Version: "0.77.0"})
	r.Nil(workerRow(t, e, enrolled.AgentUID).StartedAt)
}

func describeStart(t *testing.T, conn *websocket.Conn, uptime *int64, reason string) {
	t.Helper()

	require.NoError(t, wsjson.Write(t.Context(), conn, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeDescribe, Software: "esp32-agent", Version: "0.4.0",
		CheckTypes: []string{"http"}, Capabilities: []string{models.CapabilityIPv4},
		Pool: &agentcrypto.PoolReport{Size: 4}, UptimeSeconds: uptime, StartReason: reason,
	}))
	// The answer to a claim comes after the description was handled.
	claimJobs(t, conn, agentcrypto.ClientFrame{Version: "0.4.0"})
}
