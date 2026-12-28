package tasks_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkworker/tasks"
	"github.com/fclairamb/solidping/server/internal/workertasks"
)

// signalingClient is a fakeClient whose server signals tasks.
type signalingClient struct {
	fakeClient

	signals chan []string
}

func (c *signalingClient) SignalsTasks() bool           { return true }
func (c *signalingClient) TaskSignals() <-chan []string { return c.signals }

// TestLoopIsSilentWhilePaused: a paused client already logged why, so neither
// the claims nor the heartbeats of the loop add a line; other failures do.
func TestLoopIsSilentWhilePaused(t *testing.T) {
	t.Parallel()

	paused := fmt.Errorf("%w: refused", tasks.ErrPaused)

	for _, tc := range []struct {
		name      string
		err       error
		signals   bool
		heartbeat bool
		wantLogs  bool
	}{
		{name: "polled claims", err: paused},
		{name: "signaled claims", err: paused, signals: true},
		{name: "heartbeats", err: paused, heartbeat: true},
		{name: "another failure", err: context.DeadlineExceeded, wantLogs: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				client := &signalingClient{signals: make(chan []string, 1)}
				client.claimErr = tc.err

				if tc.heartbeat {
					client.claim = &workertasks.Claim{UID: "task-1", Kind: "fake"}
					client.heartbeatErr = tc.err
				}

				logs := &bytes.Buffer{}
				loop := &tasks.Loop{
					Client: &client.fakeClient,
					Executors: []tasks.Executor{fakeExecutor{
						run: func(ctx context.Context, _ *workertasks.Claim, rep tasks.Reporter) error {
							time.Sleep(5 * time.Minute)

							return rep.Finish(ctx, nil)
						},
					}},
					Logger: slog.New(slog.NewTextHandler(logs, nil)),
				}

				if tc.signals {
					loop.Client = client
					client.signals <- nil
				}

				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()

				loop.Run(ctx)

				require.Greater(t, client.claims.Load(), int32(5), "it keeps trying")
				require.Equal(t, tc.wantLogs, logs.Len() > 0, logs.String())
			})
		})
	}
}
