package checkworker

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/backend"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestRefusedAgentRegistersOnceAccepted: a process started while the server
// refuses its agent dials at the pace of the refusal, not every 30 s, then
// registers without a restart.
func TestRefusedAgentRegistersOnceAccepted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)

		const refusals = 6

		var (
			mu    sync.Mutex
			dials []time.Time
		)

		server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			mu.Lock()
			dials = append(dials, time.Now())
			accepted := len(dials) > refusals
			mu.Unlock()

			if !accepted {
				w.WriteHeader(http.StatusForbidden)

				return
			}

			conn, err := websocket.Accept(w, req, nil)
			if err != nil {
				return
			}

			_ = wsjson.Write(req.Context(), conn, agents.ServerFrame{
				Type: agents.MsgTypeHello, AgentUID: "agent-1", WorkerUID: "worker-1", Region: "@acme/dc1",
			})
			_ = conn.CloseNow()
		}))

		keys, err := agents.GenerateAgentKeys()
		r.NoError(err)

		logs := &bytes.Buffer{}
		logger := slog.New(slog.NewTextHandler(logs, nil))
		ws := backend.NewWSBackend("http://acme.test", "", "agent",
			&backend.Identity{AgentKeys: *keys, AgentUID: "agent-1"}, nil,
			backend.WithLogger(slog.New(slog.DiscardHandler)), backend.WithDialClient(server.Client()))

		ctx, cancel := context.WithCancel(t.Context())

		registered, err := retryRegister(
			ctx, ws, &models.Worker{Slug: "agent"}, logger, registerRetryInitial, registerRetryMax)
		r.NoError(err)
		r.Equal("worker-1", registered.UID)

		cancel()
		time.Sleep(time.Minute) // the ping loop of the connection ends at its next tick

		mu.Lock()
		defer mu.Unlock()

		for i, minutes := range []time.Duration{1, 2, 4, 8, 10, 10} {
			step := minutes * time.Minute
			r.InDelta(step.Seconds(), dials[i+1].Sub(dials[i]).Seconds(), step.Seconds()/5+1, "gap %d", i)
		}

		r.NotContains(logs.String(), "Worker registration failed", "the backend logs the refusals")
		r.Contains(logs.String(), "Worker registered after retries")
	})
}

// TestRefusalDuringClaimLogsOneWarn: the claims answered from a refusal are one
// outage for the worker, not an ERROR each.
func TestRefusalDuringClaimLogsOneWarn(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	refused := &backend.RefusedError{
		Status: http.StatusForbidden, RetryIn: time.Minute, Err: backend.ErrAgentRevoked,
	}
	worker := newCheckWorker(&config.Config{}, newClaimFailBackend(refused))
	worker.setWorker(models.NewWorker("w", "W"))
	worker.availableRunners.Store(1)

	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))

	for range 5 {
		_, err := worker.fetchAndDistributeJobs(t.Context(), logger)
		r.ErrorIs(err, backend.ErrAgentRevoked)
	}

	r.Zero(countLevel(logs.String(), "ERROR"))
	r.Equal(1, countLevel(logs.String(), "WARN"))
	r.True(worker.outage.active())
}
