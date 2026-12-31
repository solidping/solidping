package agentws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// TestIdleAwarePingerProbesOnlyASilentAgent: with an idle window, an agent
// whose frames keep arriving inside the window is never pinged (every wake is
// a skipped probe), and the same agent gone silent is pinged, but only once it is
// about to count as offline.
// The legacy schedule (positive control) pings the busy agent anyway.
func TestIdleAwarePingerProbesOnlyASilentAgent(t *testing.T) {
	t.Parallel()

	const (
		window       = 500 * time.Millisecond
		offlineAfter = 5 * window
	)

	for _, tc := range []struct {
		name     string
		schedule pingerSchedule
		wantBusy func(r *require.Assertions, pings int64)
		// minSilence is how long the agent must have been silent before its
		// first ping.
		minSilence time.Duration
	}{
		{
			name:     "idle-aware",
			schedule: idleSchedule(window, offlineAfter),
			wantBusy: func(r *require.Assertions, pings int64) {
				r.Zero(pings, "an agent heard from within the window is never pinged")
			},
			minSilence: offlineAfter - window,
		},
		{
			name:     "legacy",
			schedule: legacySchedule(window),
			wantBusy: func(r *require.Assertions, pings int64) {
				r.Positive(pings, "the legacy cadence pings whatever the traffic")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			probes := make(chan probeResult, 64)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				live := newLiveness()

				conn, err := websocket.Accept(w, req, live.acceptOptions())
				if err != nil {
					return
				}

				ctx, cancel := context.WithCancel(req.Context())
				defer cancel()

				frames := make(chan agentcrypto.ClientFrame, framesBufferSize)
				readErr := make(chan error, 1)

				go readFrames(ctx, conn, live, &relayLink{}, frames, readErr)
				go func() {
					for range frames {
						continue // drain
					}
				}()

				go runPinger(ctx, conn, live, tc.schedule, nil, probes)

				if err := <-readErr; err != nil {
					return // the client closed: the test is over
				}
			}))
			t.Cleanup(srv.Close)

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			var pings atomic.Int64

			client, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), &websocket.DialOptions{
				OnPingReceived: func(context.Context, []byte) bool {
					pings.Add(1)

					return true
				},
			})
			r.NoError(err)

			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}

			defer func() { _ = client.CloseNow() }()

			// The client must read for its automatic pongs to go out.
			clientCtx := client.CloseRead(ctx)

			// Busy: a frame every 100ms for longer than the offline delay.
			// lastFrame is taken before the write: the server hears the frame later,
			// so the silence measured from it is never too short, whatever the load.
			var lastFrame time.Time

			busyUntil := time.Now().Add(offlineAfter + window)
			for time.Now().Before(busyUntil) {
				lastFrame = time.Now()
				r.NoError(wsjson.Write(clientCtx, client, agentcrypto.ClientFrame{Type: agentcrypto.MsgTypeClaim}))
				time.Sleep(100 * time.Millisecond)
			}

			tc.wantBusy(r, pings.Load())

			// Silent: pinged, as a probe that was not skipped. (Whether its pong
			// beat the half-window timer is the legacy state machine's business,
			// and timing-dependent under load.)
			before := pings.Load()

			r.Eventually(func() bool { return pings.Load() > before }, 20*time.Second, 10*time.Millisecond)
			r.GreaterOrEqual(time.Since(lastFrame), tc.minSilence,
				"a ping sent while the phone sleeps would break its connection")

			r.Eventually(func() bool { return pings.Load()-before >= 2 }, 20*time.Second, 10*time.Millisecond,
				"a silent agent is pinged")

			sentProbe := false

			for len(probes) > 0 {
				if probe := <-probes; !probe.skipped {
					sentProbe = true
				}
			}

			r.True(sentProbe, "the pings were reported to the loop as probes")
		})
	}
}

// TestIdleSchedule: a dead agent's connection closes when the agent counts as
// offline: the first probe, then a second one as soon as the first is given up
// on, each waiting pongWait.
func TestIdleSchedule(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		pingInterval: 25 * time.Second, maxIdleMin: agentcrypto.MinMaxIdle, maxIdleMax: agentcrypto.MaxMaxIdle,
		minOfflineAfter: regions.WorkerLivenessWindow,
	}

	for _, tc := range []struct {
		window, firstProbe time.Duration
	}{
		{window: 25 * time.Second, firstProbe: 275 * time.Second},
		{window: time.Minute, firstProbe: 4 * time.Minute},
		{window: 4 * time.Minute, firstProbe: 16 * time.Minute},
		{window: 30 * time.Minute, firstProbe: 2 * time.Hour},
	} {
		t.Run(tc.window.String(), func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			seconds := agentcrypto.MaxIdleSecondsOf(tc.window)
			schedule := handler.pingerScheduleFor(seconds)

			r.Equal(tc.firstProbe, schedule.silence)
			r.Equal(regions.LivenessWindow(seconds), schedule.silence+2*schedule.pongWait)
			r.Equal(tc.window, schedule.nextWake(0), "wakes every window, to re-check revocation")
			r.Equal(time.Second, schedule.nextWake(tc.firstProbe-time.Second))
		})
	}

	require.Equal(t, legacySchedule(25*time.Second), handler.pingerScheduleFor(nil), "no window: legacy cadence")
}
