package backend_test

import (
	"context"
	"errors"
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
	"github.com/fclairamb/solidping/server/internal/checkworker/tasks"
)

// enrollErrorFrame makes refusingServer upgrade an enrollment, then refuse it
// with an error frame.
const enrollErrorFrame = -1

// refusingServer is a fakeAgentServer on an in-memory network (for synctest)
// that answers the signed reconnects and the enrollments with a status while
// one is set, and records when each dial arrived.
type refusingServer struct {
	*fakeAgentServer

	server *httptest.Server

	mu              sync.Mutex
	reconnectStatus int
	enrollStatus    int
	reconnects      []time.Time
	enrolls         []time.Time
	taskCalls       int
	open            []*websocket.Conn
	// retryAfter is the Retry-After of a refusal, "" for none.
	retryAfter string
}

func newRefusingServer(t *testing.T) *refusingServer {
	t.Helper()

	srv := &refusingServer{fakeAgentServer: &fakeAgentServer{region: "@acme/dc1"}}
	srv.handle(func(_ int, conn *websocket.Conn) {
		srv.mu.Lock()
		srv.open = append(srv.open, conn)
		srv.mu.Unlock()

		srv.serveReads(conn)
	})
	srv.server = httptest.NewTestServer(t, http.HandlerFunc(srv.route))

	return srv
}

func (s *refusingServer) route(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()

	var status int

	switch {
	case req.Method == http.MethodPost:
		s.taskCalls++
		status = http.StatusNoContent
	case req.Header.Get("X-Sp-Agent-Uid") != "":
		s.reconnects = append(s.reconnects, time.Now())
		status = s.reconnectStatus
	default:
		s.enrolls = append(s.enrolls, time.Now())
		status = s.enrollStatus
	}
	s.mu.Unlock()

	switch status {
	case 0:
		s.serve(w, req)
	case enrollErrorFrame:
		s.refuseEnrollFrame(w, req)
	default:
		if s.retryAfter != "" {
			w.Header().Set("Retry-After", s.retryAfter)
		}

		w.WriteHeader(status)
	}
}

func (s *refusingServer) refuseEnrollFrame(w http.ResponseWriter, req *http.Request) {
	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}

	var enroll agents.ClientFrame

	_ = wsjson.Write(req.Context(), conn, agents.ServerFrame{
		Type: agents.MsgTypeHello, SealingKinds: s.sealingKinds(),
	})
	_ = wsjson.Read(req.Context(), conn, &enroll)
	_ = wsjson.Write(req.Context(), conn, agents.ServerFrame{
		Type: agents.MsgTypeError, Code: "QUOTA_EXCEEDED", Title: "too many agents",
	})
	_ = conn.Close(4401, "enrollment failed")
}

// answer sets the status of the next reconnects and enrollments, 0 to accept.
func (s *refusingServer) answer(reconnect, enroll int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reconnectStatus, s.enrollStatus = reconnect, enroll
}

// dropAll closes every open connection from the server side.
func (s *refusingServer) dropAll() {
	synctest.Wait() // the handler of a connection just accepted records it

	s.mu.Lock()
	open := s.open
	s.open = nil
	s.mu.Unlock()

	for _, conn := range open {
		_ = conn.CloseNow()
	}
}

func (s *refusingServer) reconnectTimes() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]time.Time(nil), s.reconnects...)
}

func (s *refusingServer) enrollCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.enrolls)
}

func (s *refusingServer) taskCallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.taskCalls
}

// agent returns a backend with a stored identity.
func (s *refusingServer) agent(t *testing.T, token string, logs *capturingHandler) *backend.WSBackend {
	t.Helper()

	keys, err := agents.GenerateAgentKeys()
	require.NoError(t, err)

	return backend.NewWSBackend("http://acme.test", token, "agent",
		&backend.Identity{AgentKeys: *keys, AgentUID: "agent-1", Region: "@acme/dc1"}, nil,
		backend.WithLogger(slog.New(logs)), backend.WithDialClient(s.server.Client()))
}

// messages returns the messages logged at level, in order.
func (h *capturingHandler) messages(level slog.Level) []string {
	h.sink.mu.Lock()
	defer h.sink.mu.Unlock()

	var out []string

	for _, entry := range h.sink.entries {
		if entry.level == level {
			out = append(out, entry.msg)
		}
	}

	return out
}

func (h *capturingHandler) count(level slog.Level, msg string) int {
	count := 0

	for _, got := range h.messages(level) {
		if got == msg {
			count++
		}
	}

	return count
}

const (
	msgRevoked      = "this agent was revoked: remove its stored identity and enroll it again with a new token, or stop it"
	msgStillRefused = "agent is still refused by the server"
)

// refusalSteps is the pace of the dials of a refusal, before jitter.
func refusalSteps() []time.Duration {
	return []time.Duration{
		time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute,
	}
}

// requirePace checks the gaps between consecutive dials, within the ±20% jitter.
func requirePace(t *testing.T, dials []time.Time, steps []time.Duration) {
	t.Helper()
	require.GreaterOrEqual(t, len(dials), len(steps)+1)

	for i, step := range steps {
		gap := dials[i+1].Sub(dials[i])
		// One second more: the callers poll every second.
		require.GreaterOrEqual(t, gap, step*8/10, "gap %d", i)
		require.LessOrEqual(t, gap, step*12/10+time.Second, "gap %d", i)
	}
}

// hammer claims, sends another request and registers every second until ctx
// ends, as the fetcher, the runners and a registration would.
func hammer(ctx context.Context, ws *backend.WSBackend) {
	for _, call := range []func(){
		func() { _, _, _ = ws.ClaimJobs(ctx, "", nil, 1, 0, 0) },
		func() { _, _ = ws.SetMaxIdle(ctx, 0) },
		func() { _, _ = ws.Register(ctx, nil) },
	} {
		go func() {
			for ctx.Err() == nil {
				call()

				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
				}
			}
		}()
	}
}

// TestRefusedAgentSharesOnePace: revoked, or deleted without a token, an agent
// whose supervisor, requests and registration all want a connection dials once
// per step, and says it once in plain words.
func TestRefusedAgentSharesOnePace(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		status        int
		token         string
		enroll        int
		wantError     string
		enrollsPerTry int
	}{
		{"revoked", http.StatusForbidden, "", 0, msgRevoked, 0},
		{"revoked with a token never enrolls", http.StatusForbidden, "spe_token", 0, msgRevoked, 0},
		{
			"too many processes, never enrolls", http.StatusTooManyRequests, "spe_token", 0,
			"the server holds this agent back: too many of its processes started in a short time; " +
				"find what restarts it, or what else runs with its keys", 0,
		},
		{
			"not accepted, no token", http.StatusUnauthorized, "", 0,
			"the server does not accept this agent: it was deleted, or its clock is wrong; " +
				"enroll it with a token, check the clock, or stop it", 0,
		},
		{
			"token refused as well", http.StatusUnauthorized, "spe_used", http.StatusUnauthorized,
			"the server accepts neither this agent nor its enrollment token: " +
				"the agent was deleted, or its clock is wrong; set a new enrollment token, check the clock, or stop it", 1,
		},
		{
			"enrollment refused after the upgrade", http.StatusUnauthorized, "spe_token", enrollErrorFrame,
			"the server accepts neither this agent nor its enrollment token: " +
				"the agent was deleted, or its clock is wrong; set a new enrollment token, check the clock, or stop it", 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := require.New(t)
				ctx, cancel := context.WithCancel(t.Context())
				srv := newRefusingServer(t)
				logs := newCapturingHandler()
				ws := srv.agent(t, tc.token, logs)

				_, err := ws.Register(ctx, nil)
				r.NoError(err)
				time.Sleep(10 * time.Second)

				srv.answer(tc.status, tc.enroll)
				srv.dropAll()
				synctest.Wait()
				hammer(ctx, ws)

				time.Sleep(50 * time.Minute)
				cancel()
				synctest.Wait()

				dials := srv.reconnectTimes()[1:] // without the accepted one
				requirePace(t, dials, refusalSteps())
				r.Equal(len(dials)*tc.enrollsPerTry, srv.enrollCount())

				r.Equal([]string{tc.wantError}, logs.messages(slog.LevelError))
				r.Equal(len(dials)-1, logs.count(slog.LevelWarn, msgStillRefused), "one WARN per dial")
				r.Zero(logs.count(slog.LevelWarn, "agent reconnect attempt failed"))
				r.LessOrEqual(logs.count(slog.LevelWarn,
					"Server refused the persisted agent identity, enrolling again with SP_AGENT_ENROLLMENT_TOKEN"), 1)

				attrs := logs.warnAttrs(msgStillRefused)
				r.Equal("agent-1", attrs["agent_uid"])
				r.Contains(attrs, "status")
				r.Contains(attrs, "retry_in")
			})
		})
	}
}

// TestRefusedRequestReturnsAtOnce: a request made during a refusal gets the
// refusal without waiting nor dialing, and so do the worker task calls.
func TestRefusedRequestReturnsAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)
		srv := newRefusingServer(t)
		srv.answer(http.StatusForbidden, 0)
		ws := srv.agent(t, "", newCapturingHandler())

		_, err := ws.Register(t.Context(), nil)
		r.ErrorIs(err, backend.ErrAgentRevoked)

		time.Sleep(20 * time.Second)

		start := time.Now()
		_, _, err = ws.ClaimJobs(t.Context(), "", nil, 1, 0, 0)

		var refused *backend.RefusedError

		r.ErrorAs(err, &refused)
		r.Equal(http.StatusForbidden, refused.Status)
		r.ErrorContains(err, "the server refuses this agent, next try in ")
		r.InDelta(40, refused.RetryIn.Seconds(), 12.1)
		r.Zero(time.Since(start))
		r.Len(srv.reconnectTimes(), 1)

		_, err = ws.TaskClient().Claim(t.Context(), []string{"fake"})
		r.ErrorIs(err, tasks.ErrPaused)
		r.Zero(srv.taskCallCount())
	})
}

// TestTooManyBootsWaitsForRetryAfter: the next dial never comes before the
// server's Retry-After, nor later than the longest refusal wait because of it.
func TestTooManyBootsWaitsForRetryAfter(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, retryAfter string
		minWait, maxWait time.Duration
	}{
		{"longer than the first step", "300", 5 * time.Minute, 5 * time.Minute},
		{"shorter", "20", 48 * time.Second, 72 * time.Second},
		{"absurd", "999999999999", 10 * time.Minute, 10 * time.Minute},
		{"negative", "-5", 48 * time.Second, 72 * time.Second},
		{"not a number", "soon", 48 * time.Second, 72 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := require.New(t)
				srv := newRefusingServer(t)
				srv.retryAfter = tc.retryAfter
				srv.answer(http.StatusTooManyRequests, 0)
				ws := srv.agent(t, "", newCapturingHandler())

				_, err := ws.Register(t.Context(), nil)
				r.ErrorIs(err, backend.ErrTooManyBoots)
				r.ErrorContains(err, backend.ErrTooManyBoots.Error())

				var refused *backend.RefusedError

				r.ErrorAs(err, &refused)
				r.Equal(http.StatusTooManyRequests, refused.Status)
				r.GreaterOrEqual(refused.RetryIn, tc.minWait)
				r.LessOrEqual(refused.RetryIn, tc.maxWait)

				_, _, err = ws.ClaimJobs(t.Context(), "", nil, 1, 0, 0)
				r.ErrorAs(err, &refused)
				r.Len(srv.reconnectTimes(), 1)
			})
		})
	}
}

// TestRefusalEnds: the next due dial connects without a restart, and a later
// refusal starts over at one minute with its own ERROR.
func TestRefusalEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)
		ctx, cancel := context.WithCancel(t.Context())
		srv := newRefusingServer(t)
		logs := newCapturingHandler()
		ws := srv.agent(t, "", logs)

		_, err := ws.Register(ctx, nil)
		r.NoError(err)

		srv.answer(http.StatusForbidden, 0)
		srv.dropAll()
		time.Sleep(5 * time.Minute) // refused at 0, 1 and 3 min
		r.Len(srv.reconnectTimes(), 4)
		r.False(ws.Connected())

		srv.answer(0, 0)
		time.Sleep(4 * time.Minute)
		r.True(ws.Connected())
		r.Len(srv.reconnectTimes(), 5)
		r.Equal(2, logs.count(slog.LevelInfo, "agent reconnected"))

		srv.answer(http.StatusForbidden, 0)
		srv.dropAll()
		time.Sleep(4 * time.Minute)
		cancel()
		synctest.Wait()

		requirePace(t, srv.reconnectTimes()[5:], refusalSteps()[:2])
		r.Equal([]string{msgRevoked, msgRevoked}, logs.messages(slog.LevelError))
	})
}

// TestRefusalStatusChangeIsAnError: revoked, then deleted. The pace goes on,
// and the new reason is logged in plain words.
func TestRefusalStatusChangeIsAnError(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)
		srv := newRefusingServer(t)
		logs := newCapturingHandler()
		ws := srv.agent(t, "", logs)

		srv.answer(http.StatusForbidden, 0)

		for _, status := range []int{http.StatusForbidden, http.StatusUnauthorized, http.StatusUnauthorized} {
			srv.answer(status, 0)

			_, err := ws.Register(t.Context(), nil)

			var refused *backend.RefusedError

			r.ErrorAs(err, &refused)
			r.Equal(status, refused.Status)
			time.Sleep(refused.RetryIn)
		}

		requirePace(t, srv.reconnectTimes(), refusalSteps()[:2])

		errorLogs := logs.messages(slog.LevelError)
		r.Len(errorLogs, 2)
		r.Equal(msgRevoked, errorLogs[0])
		r.Contains(errorLogs[1], "does not accept this agent")
		r.Equal(1, logs.count(slog.LevelWarn, msgStillRefused))
	})
}

// TestTokenReplacesARefusedIdentityAtOnce: a 401 with a working token enrolls
// on the first refusal, and no refusal is recorded.
func TestTokenReplacesARefusedIdentityAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)
		srv := newRefusingServer(t)
		srv.answer(http.StatusUnauthorized, 0)

		logs := newCapturingHandler()
		ws := srv.agent(t, "spe_token", logs)
		start := time.Now()

		ctx, cancel := context.WithCancel(t.Context())

		_, err := ws.Register(ctx, nil)
		r.NoError(err)
		r.Zero(time.Since(start))
		r.Equal(1, srv.enrollCount())
		r.Empty(logs.messages(slog.LevelError))

		cancel()
		srv.dropAll()
		time.Sleep(time.Minute) // the ping loop of the connection ends at its next tick
	})
}

// TestOtherFailuresKeepTheNormalBackoff: a 5xx, no answer, another status, or
// an enrollment that gets a 5xx are not refusals, also right after one.
func TestOtherFailuresKeepTheNormalBackoff(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name              string
		token             string
		reconnect, enroll int
	}{
		{"5xx", "", http.StatusServiceUnavailable, 0},
		{"other status", "", http.StatusNotFound, 0},
		{"enrollment gets a 5xx", "spe_token", http.StatusUnauthorized, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := require.New(t)
				ctx, cancel := context.WithCancel(t.Context())
				srv := newRefusingServer(t)
				logs := newCapturingHandler()
				ws := srv.agent(t, tc.token, logs)

				_, err := ws.Register(ctx, nil)
				r.NoError(err)

				srv.answer(http.StatusForbidden, 0)
				srv.dropAll()
				synctest.Wait()

				srv.answer(tc.reconnect, tc.enroll)
				time.Sleep(3 * time.Minute)
				cancel()
				synctest.Wait()

				dials := srv.reconnectTimes()[1:]
				requirePace(t, dials, []time.Duration{time.Minute, 5 * time.Second})
				r.Greater(len(dials), 4, "the backoff is back to seconds")
				r.LessOrEqual(dials[len(dials)-1].Sub(dials[len(dials)-2]), 72*time.Second)
				r.Len(logs.messages(slog.LevelError), 1)
				r.Positive(logs.count(slog.LevelWarn, "agent reconnect attempt failed"))
			})
		})
	}
}

// errNoAnswer is what a dial gets when the server cannot be reached.
var errNoAnswer = errors.New("connection refused")

// switchTransport answers with next, or fails without an answer.
type switchTransport struct {
	next  http.RoundTripper
	down  bool
	dials []time.Time
}

func (s *switchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.dials = append(s.dials, time.Now())

	if s.down {
		return nil, errNoAnswer
	}

	return s.next.RoundTrip(req)
}

// TestNoAnswerEndsTheRefusal: a server that stops answering after a refusal is
// an ordinary outage, paced in seconds.
func TestNoAnswerEndsTheRefusal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := require.New(t)
		srv := newRefusingServer(t)
		srv.answer(http.StatusForbidden, 0)

		keys, err := agents.GenerateAgentKeys()
		r.NoError(err)

		transport := &switchTransport{next: srv.server.Client().Transport}
		ws := backend.NewWSBackend("http://acme.test", "", "agent",
			&backend.Identity{AgentKeys: *keys, AgentUID: "agent-1"}, nil,
			backend.WithLogger(slog.New(newCapturingHandler())),
			backend.WithDialClient(&http.Client{Transport: transport}))

		_, err = ws.Register(t.Context(), nil)

		var refused *backend.RefusedError

		r.ErrorAs(err, &refused)

		transport.down = true

		time.Sleep(refused.RetryIn)

		for range 3 {
			_, err = ws.Register(t.Context(), nil)
			r.ErrorIs(err, backend.ErrConnLost)
			r.NotErrorAs(err, &refused)
		}

		requirePace(t, transport.dials, []time.Duration{time.Minute, 5 * time.Second, 5 * time.Second})
	})
}
