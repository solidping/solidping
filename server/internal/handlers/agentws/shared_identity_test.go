package agentws_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/agentboots"
	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/checkworker/scheduling"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/handlers/agentws"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
	"github.com/fclairamb/solidping/server/internal/handlers/workers"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifier"
	"github.com/fclairamb/solidping/server/internal/testsupport"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
)

// Two live processes with one agent identity (spec 2026-12-30-01).

const (
	// portSharedIdentityPG is distinct from every other embedded-Postgres port
	// in this repo.
	portSharedIdentityPG = 15937

	lostLeaseLine    = "Agent result"
	sharedLine       = "two processes use the identity of this agent"
	upgradeLostLine  = "agent did not come back on the server version after an upgrade request"
	upgradeStaleLine = "came back on its old version"
)

// liveProcess is an agent process whose connection is always being read, as a
// real one: it answers the server's pings.
type liveProcess struct {
	t      *testing.T
	conn   *websocket.Conn
	frames chan agentcrypto.ServerFrame
	next   int
}

func startProcess(t *testing.T, conn *websocket.Conn) *liveProcess {
	t.Helper()

	proc := &liveProcess{t: t, conn: conn, frames: make(chan agentcrypto.ServerFrame, 256)}

	go func() {
		for {
			var frame agentcrypto.ServerFrame
			if err := wsjson.Read(context.Background(), conn, &frame); err != nil {
				return
			}

			proc.frames <- frame
		}
	}()

	return proc
}

// await returns the first frame that matches.
func (p *liveProcess) await(what string, match func(*agentcrypto.ServerFrame) bool) agentcrypto.ServerFrame {
	p.t.Helper()

	deadline := time.After(10 * time.Second)

	for {
		select {
		case frame := <-p.frames:
			if match(&frame) {
				return frame
			}
		case <-deadline:
			require.Fail(p.t, "no frame", what)
		}
	}
}

func (p *liveProcess) ask(frame agentcrypto.ClientFrame) agentcrypto.ServerFrame {
	p.t.Helper()

	p.next++
	frame.ID = fmt.Sprintf("f%d", p.next)
	require.NoError(p.t, wsjson.Write(p.t.Context(), p.conn, frame))

	return p.await("answer to "+frame.Type, func(got *agentcrypto.ServerFrame) bool { return got.ID == frame.ID })
}

func (p *liveProcess) claim() []agentcrypto.AgentJob {
	p.t.Helper()

	return p.ask(agentcrypto.ClientFrame{Type: agentcrypto.MsgTypeClaim, MaxJobs: 5}).Jobs
}

func (p *liveProcess) submit(job *agentcrypto.AgentJob) agentcrypto.ServerFrame {
	p.t.Helper()
	require.NotNil(p.t, job.LeaseToken)

	return p.ask(agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, JobUID: job.UID, LeaseToken: *job.LeaseToken,
		Status: int(models.ResultStatusUp), Output: map[string]any{},
	})
}

func (p *liveProcess) close() { _ = p.conn.Close(websocket.StatusNormalClosure, "bye") }

func signOfLife(d time.Duration) func(*agentws.Handler) {
	return func(h *agentws.Handler) { h.SetSignOfLifeTimeout(d) }
}

func (e *env) boot(agentUID, bootID string) *models.AgentBoot {
	e.t.Helper()

	boots, err := agentboots.List(e.t.Context(), e.dbSvc.DB(), agentUID)
	require.NoError(e.t, err)

	for i := range boots[agentUID] {
		if boots[agentUID][i].BootID == bootID {
			return &boots[agentUID][i]
		}
	}

	return nil
}

// TestSharedIdentityKeepsLeases: two live processes with the same keys never
// take each other's leases, on the first connection of the second one or when
// they reconnect in turn or together. Each run gives one result.
//
//nolint:paralleltest // captures slog.Default()
func TestSharedIdentityKeepsLeases(t *testing.T) {
	logs := captureLogs(t)
	r := require.New(t)
	timeout := time.Second
	e := newEnvConfigured(t, nil, signOfLife(timeout))
	drainOnCleanup(t, e)

	first := e.createCheck("first", []string{testRegion})

	conn, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
	one := startProcess(t, conn)

	jobsOne := one.claim()
	r.Len(jobsOne, 1)

	two := startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-2"))
	r.Empty(two.claim(), "the second process gets no job the first one leased")

	time.Sleep(timeout + 200*time.Millisecond)

	leasedBy := func(check *models.Check, bootID string) {
		t.Helper()

		job := e.jobFor(check.UID)
		r.NotNil(job.LeaseBootID, "the lease was freed")
		r.Equal(bootID, *job.LeaseBootID)
	}
	leasedBy(first, "boot-1")
	r.Empty(two.claim())

	second := e.createCheck("second", []string{testRegion})
	jobsTwo := two.claim()
	r.Len(jobsTwo, 1)

	// Each side reconnects in turn, then both at once.
	one.close()
	one = startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n2", "boot-1"))
	two.close()
	two = startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n3", "boot-2"))
	leasedBy(first, "boot-1")
	leasedBy(second, "boot-2")

	one.close()
	two.close()
	r.Eventually(func() bool {
		return e.boot(enrolled.AgentUID, "boot-1").ConnID == nil && e.boot(enrolled.AgentUID, "boot-2").ConnID == nil
	}, 5*time.Second, 10*time.Millisecond, "a closed connection is recorded")

	one = startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n4", "boot-1"))
	two = startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n5", "boot-2"))
	leasedBy(first, "boot-1")
	leasedBy(second, "boot-2")
	r.Empty(one.claim())
	r.Empty(two.claim())

	r.Equal(agentcrypto.MsgTypeAck, one.submit(&jobsOne[0]).Type)
	r.Equal(agentcrypto.MsgTypeAck, two.submit(&jobsTwo[0]).Type)

	for _, check := range []*models.Check{first, second} {
		count, err := e.dbSvc.DB().NewSelect().Model((*models.Result)(nil)).
			Where("check_uid = ?", check.UID).Where("worker_uid = ?", enrolled.WorkerUID).Count(t.Context())
		r.NoError(err)
		r.Equal(1, count, "one result per run")
	}

	r.NotContains(logs.String(), lostLeaseLine)
	r.NotContains(logs.String(), sharedLine, "an overlap below the threshold is a rolling update")
}

// TestSilentConnectionLosesItsLeases: the restarted agent finds the connection
// of its predecessor still open (a power cut). Its hello does not wait, and the
// leases come back after the sign-of-life timeout, long before the keepalive
// notices. A late result of the old process says why it was refused.
//
//nolint:paralleltest // captures slog.Default()
func TestSilentConnectionLosesItsLeases(t *testing.T) {
	logs := captureLogs(t)
	r := require.New(t)
	e := newEnvConfigured(t, nil, signOfLife(700*time.Millisecond))
	drainOnCleanup(t, e)

	check := e.createCheck("web", []string{testRegion})

	// Nobody reads this connection once the claim is answered: no pong.
	silent, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
	jobs := roundTrip(t, silent, agentcrypto.ClientFrame{Type: agentcrypto.MsgTypeClaim, ID: "c1", MaxJobs: 5}).Jobs
	r.Len(jobs, 1)

	conn := e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-2")
	r.NotNil(e.jobFor(check.UID).LeaseToken, "the hello came before the wait was over")

	restarted := startProcess(t, conn)
	r.Empty(restarted.claim(), "claims are answered during the wait")
	restarted.await("jobs-available", func(frame *agentcrypto.ServerFrame) bool {
		return frame.Type == agentcrypto.MsgTypeJobsAvailable
	})

	again := restarted.claim()
	r.Len(again, 1)
	r.Equal(jobs[0].UID, again[0].UID)

	late := roundTrip(t, silent, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "r1", JobUID: jobs[0].UID, LeaseToken: *jobs[0].LeaseToken,
		Status: int(models.ResultStatusUp), Output: map[string]any{},
	})
	r.Equal(agentcrypto.MsgTypeError, late.Type)
	r.Contains(logs.String(), "its lease was released when another process of the same agent connected")
	r.NotContains(logs.String(), "arrived after its lease expired")
	r.Equal("boot-2", *e.jobFor(check.UID).LeaseBootID, "the new process keeps its lease")
}

// probeCountingNotifier counts the open agent.probe subscriptions.
type probeCountingNotifier struct {
	notifier.EventNotifier

	open atomic.Int32
}

func (n *probeCountingNotifier) Listen(eventType string) <-chan string {
	if eventType == agentws.EventAgentProbe {
		n.open.Add(1)
	}

	return n.EventNotifier.Listen(eventType)
}

func (n *probeCountingNotifier) Unlisten(eventType string, target <-chan string) {
	if eventType == agentws.EventAgentProbe {
		n.open.Add(-1)
	}

	n.EventNotifier.Unlisten(eventType, target)
}

// probeOnRegister connects the process rival right after a connection of
// another one is recorded, before that connection goes any further, and asks
// for a sign of life as the rival's replica would.
type probeOnRegister struct {
	checkjobsvc.Service

	events notifier.EventNotifier
	rival  atomic.Pointer[checkjobsvc.BootConnection]
	// outcome receives what the rival's connection found.
	outcome chan *checkjobsvc.BootOutcome
}

func (s *probeOnRegister) ReleaseLeasesOnNewBoot(
	ctx context.Context, conn *checkjobsvc.BootConnection,
) (*checkjobsvc.BootOutcome, error) {
	own, err := s.Service.ReleaseLeasesOnNewBoot(ctx, conn)

	rival := s.rival.Swap(nil)
	if err != nil || rival == nil {
		return own, err
	}

	found, err := s.Service.ReleaseLeasesOnNewBoot(ctx, rival)
	if err != nil {
		return nil, err
	}

	s.outcome <- found

	return own, s.events.Notify(ctx, agentws.EventAgentProbe, rival.AgentUID)
}

// TestProbeRightAfterRegistrationIsAnswered: a process that is still connecting
// when it is asked for a sign of life gives one, and keeps its leases. Its
// subscription ends with the connection.
func TestProbeRightAfterRegistrationIsAnswered(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	events := &probeCountingNotifier{}
	jobs := &probeOnRegister{events: events, outcome: make(chan *checkjobsvc.BootOutcome, 1)}
	e := newEnvConfigured(t, nil, func(h *agentws.Handler) {
		h.WrapServices(func(
			svc checkjobsvc.Service, inner notifier.EventNotifier,
		) (checkjobsvc.Service, notifier.EventNotifier) {
			jobs.Service, events.EventNotifier = svc, inner

			return jobs, events
		})
	})
	drainOnCleanup(t, e)

	check := e.createCheck("web", []string{testRegion})
	conn, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
	proc := startProcess(t, conn)
	r.Len(proc.claim(), 1)

	// A network blip. The old connection must be gone: only the new one may
	// answer.
	proc.close()
	r.Eventually(func() bool {
		return e.boot(enrolled.AgentUID, "boot-1").ConnID == nil && events.open.Load() == 0
	}, 5*time.Second, 10*time.Millisecond)

	rival := &checkjobsvc.BootConnection{
		AgentUID: enrolled.AgentUID, WorkerUID: enrolled.WorkerUID, BootID: "boot-2", ConnID: "rival",
	}
	jobs.rival.Store(rival)

	// It says nothing by itself, it only answers pings.
	proc = startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-1"))

	outcome := <-jobs.outcome
	r.Equal([]string{"boot-1"}, outcome.Unproven)
	r.Eventually(func() bool {
		return e.boot(enrolled.AgentUID, "boot-1").LastSeenAt.After(outcome.FirstSeenAt)
	}, 5*time.Second, 10*time.Millisecond, "the sign of life was never given")

	released, err := jobs.ReleaseSilentBootLeases(t.Context(), rival, outcome)
	r.NoError(err)
	r.Zero(released)
	r.Equal("boot-1", *e.jobFor(check.UID).LeaseBootID, "a live process keeps its lease")

	proc.close()
	r.Eventually(func() bool { return events.open.Load() == 0 }, 5*time.Second, 10*time.Millisecond,
		"the subscription outlived the connection")
}

// TestNewProcessLeavingDuringTheWait: nobody frees the leases then, they expire.
func TestNewProcessLeavingDuringTheWait(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	// The server must see the new process leave before the wait ends: a few
	// hundred milliseconds are not enough for that on a loaded machine.
	const wait = 5 * time.Second

	e := newEnvConfigured(t, nil, signOfLife(wait))
	check := e.createCheck("web", []string{testRegion})

	silent, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
	r.Len(roundTrip(t, silent, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeClaim, ID: "c1", MaxJobs: 5,
	}).Jobs, 1)

	_ = e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-2").Close(websocket.StatusNormalClosure, "bye")
	time.Sleep(wait + time.Second)
	r.NotNil(e.jobFor(check.UID).LeaseToken)
}

// TestSharedIdentityWarnsOnce: past the overlap threshold, one WARN names both
// processes, whatever the number of frames; it is gone with one of them.
func TestSharedIdentityWarnsOnce(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	logs := &lockedBuffer{}
	overlap := 100 * time.Millisecond
	e := newEnvConfigured(t, nil, func(h *agentws.Handler) {
		h.SetSharedOverlap(overlap)
		h.SetLogger(slog.New(slog.NewTextHandler(logs, nil)))
	})

	conn, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
	one := startProcess(t, conn)
	one.claim()
	r.NotContains(logs.String(), sharedLine)

	two := startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-2"))

	for range 20 {
		one.claim()
		two.claim()
		time.Sleep(overlap / 5)
	}

	out := logs.String()
	r.Equal(1, strings.Count(out, sharedLine))
	r.Contains(out, "agent="+enrolled.AgentUID)
	r.Contains(out, "boot_id=boot-1")
	r.Contains(out, "second_boot_id=boot-2")
}

// TestSharedIdentityUpgrade: the second process says nothing while the first
// one has time to upgrade, neither on its own connection nor by reconnecting,
// and warns once the deadline passed. A process started after the request is the
// restarted one.
//
//nolint:paralleltest // mutates version.Version and slog.Default()
func TestSharedIdentityUpgrade(t *testing.T) {
	withServerVersion(t, upgradeServer)

	// start connects two processes and has the first one asked to upgrade.
	start := func(t *testing.T, timeout time.Duration) (*env, *agentcrypto.AgentKeys, string, *liveProcess) {
		t.Helper()

		e := newEnvConfigured(t, nil, fastUpgrades(timeout))
		drainOnCleanup(t, e)

		conn, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
		one := startProcess(t, conn)
		two := startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-2"))

		one.ask(followingClaim("", upgradeDrifted))
		one.await("upgrade", func(frame *agentcrypto.ServerFrame) bool {
			return frame.Type == agentcrypto.MsgTypeUpgrade
		})
		two.ask(followingClaim("", upgradeDrifted))

		return e, keys, enrolled.AgentUID, two
	}

	//nolint:paralleltest // see above
	t.Run("silent before the deadline", func(t *testing.T) {
		logs := captureLogs(t)
		e, keys, agentUID, two := start(t, time.Hour)

		time.Sleep(quietWindow)
		two.close()
		two = startProcess(t, e.reconnectBoot(keys, agentUID, "n2", "boot-2"))
		two.ask(followingClaim("", upgradeDrifted))
		time.Sleep(quietWindow)

		require.NotContains(t, logs.String(), upgradeLostLine)
		require.NotContains(t, logs.String(), upgradeStaleLine)

		restarted := startProcess(t, e.reconnectBoot(keys, agentUID, "n3", "boot-3"))
		restarted.ask(followingClaim("", upgradeDrifted))
		require.Contains(t, logs.String(), upgradeStaleLine)
	})

	//nolint:paralleltest // see above
	t.Run("warns after the deadline", func(t *testing.T) {
		logs := captureLogs(t)
		start(t, 500*time.Millisecond)
		require.NotContains(t, logs.String(), upgradeLostLine)
		require.Eventually(t, func() bool { return strings.Contains(logs.String(), upgradeLostLine) },
			frameWait, 20*time.Millisecond)
	})
}

// releaseAfter holds the release of a silent process until gate is closed.
type releaseAfter struct {
	checkjobsvc.Service

	gate <-chan struct{}
}

func (s *releaseAfter) ReleaseSilentBootLeases(
	ctx context.Context, boot *checkjobsvc.BootConnection, outcome *checkjobsvc.BootOutcome,
) (int, error) {
	select {
	case <-s.gate:
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	return s.Service.ReleaseSilentBootLeases(ctx, boot, outcome)
}

// TestBootTrackingFailuresKeepTheConnection: the agent works without the
// tracking of its processes.
func TestBootTrackingFailuresKeepTheConnection(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	logs := &lockedBuffer{}
	// The release of the silent process runs a sign-of-life timeout after the
	// second process connects: hold it until the table is gone, however slow
	// the test is.
	dropped := make(chan struct{})
	e := newEnvConfigured(t, nil, func(h *agentws.Handler) {
		h.SetSignOfLifeTimeout(300 * time.Millisecond)
		h.SetSharedOverlap(0)
		h.SetLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		h.WrapServices(func(
			svc checkjobsvc.Service, inner notifier.EventNotifier,
		) (checkjobsvc.Service, notifier.EventNotifier) {
			return &releaseAfter{Service: svc, gate: dropped}, inner
		})
	})
	e.createCheck("web", []string{testRegion})

	_, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "boot-1")
	two := startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n1", "boot-2"))

	_, err := e.dbSvc.DB().NewDropTable().Model((*models.AgentBoot)(nil)).Exec(t.Context())
	r.NoError(err)
	close(dropped)

	r.Len(two.claim(), 1)
	r.Contains(logs.String(), "could not check for a shared agent identity")
	r.Eventually(func() bool {
		return strings.Contains(logs.String(), "failed to release the leases of a silent agent process")
	}, 5*time.Second, 10*time.Millisecond)

	three := startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, "n2", "boot-3"))
	three.claim()
	r.Contains(logs.String(), "failed to release the leases of a previous agent process")
}

// refuseBoot connects as the process bootID and requires a 429, whose
// Retry-After it returns.
func (e *env) refuseBoot(keys *agentcrypto.AgentKeys, agentUID, bootID string) time.Duration {
	e.t.Helper()

	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.server.URL+"/api/v1/agent/ws", nil)
	require.NoError(e.t, err)

	req.Header = signedReconnectHeaders(e.t, keys, agentUID, uuid.NewString())
	req.Header.Set(agentcrypto.HeaderBootID, bootID)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	require.NoError(e.t, resp.Body.Close())
	require.Equal(e.t, http.StatusTooManyRequests, resp.StatusCode)

	seconds, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	require.NoError(e.t, err)

	return time.Duration(seconds) * time.Second
}

// TestNewProcessesAreLimited: over the limit, a new process gets a 429 and
// nothing is written. A known one connects all the same, as do another agent
// and, once Retry-After has passed, the refused one.
func TestNewProcessesAreLimited(t *testing.T) {
	t.Parallel()
	exerciseBootLimit(t, func(clock *testClock) *bootLimitEnv {
		e := newEnvConfigured(t, nil, func(h *agentws.Handler) { h.SetBootClock(clock.Now) })

		return &bootLimitEnv{env: e, bunDB: e.dbSvc.DB(), orgUID: e.org.UID}
	})
}

// TestNewProcessesAreLimitedPostgres is TestNewProcessesAreLimited on Postgres.
//
//nolint:paralleltest // embedded Postgres on a fixed port
func TestNewProcessesAreLimitedPostgres(t *testing.T) {
	svc, org := newSharedIdentityPostgres(t)

	exerciseBootLimit(t, func(clock *testClock) *bootLimitEnv {
		e := newPostgresReplica(t, svc, org, time.Second)
		e.handler.SetBootClock(clock.Now)

		return &bootLimitEnv{env: e, bunDB: svc.DB(), orgUID: org.UID}
	})
}

type bootLimitEnv struct {
	*env

	bunDB  *bun.DB
	orgUID string
}

func (e *bootLimitEnv) newAgent(name string) (*agentcrypto.AgentKeys, string) {
	e.t.Helper()

	keys, err := agentcrypto.GenerateAgentKeys()
	require.NoError(e.t, err)

	agent := models.NewAgent(e.orgUID, testRegion, name, keys.Ed25519PublicKey, keys.X25519Recipient, "fp-"+name)
	_, err = e.bunDB.NewInsert().Model(agent).Exec(e.t.Context())
	require.NoError(e.t, err)

	return keys, agent.UID
}

func exerciseBootLimit(t *testing.T, newEnv func(*testClock) *bootLimitEnv) {
	t.Helper()
	r := require.New(t)
	clock := &testClock{now: time.Now()}
	e := newEnv(clock)
	keys, agentUID := e.newAgent("flood")

	connect := func(bootID string) {
		t.Helper()

		_ = e.reconnectBoot(keys, agentUID, uuid.NewString(), bootID).CloseNow()
	}

	for i := range agentws.NewBootBurst {
		connect(fmt.Sprintf("boot-%d", i))
	}

	// state is all a connection writes about the processes of the agent.
	state := func() (string, []models.AgentBoot) {
		worker := new(models.Worker)
		r.NoError(e.bunDB.NewSelect().Model(worker).
			Where("slug = ?", agentcrypto.WorkerSlug(agentUID)).Scan(t.Context()))
		r.NotNil(worker.BootID)

		var boots []models.AgentBoot
		r.NoError(e.bunDB.NewSelect().Model(&boots).
			Where("agent_uid = ?", agentUID).OrderExpr("boot_id").Scan(t.Context()))

		return *worker.BootID, boots
	}

	last := fmt.Sprintf("boot-%d", agentws.NewBootBurst-1)

	// Wait for the connections to be closed on the server's side too.
	r.Eventually(func() bool {
		_, boots := state()

		return !slices.ContainsFunc(boots, func(boot models.AgentBoot) bool { return boot.ConnID != nil })
	}, 10*time.Second, 10*time.Millisecond)

	workerBoot, boots := state()
	r.Equal(last, workerBoot)
	r.Len(boots, agentboots.MaxPerAgent)

	wait := agentws.NewBootWindow / agentws.NewBootBurst
	for range 3 {
		r.Equal(wait, e.refuseBoot(keys, agentUID, "one-too-many"))
	}

	workerAfter, bootsAfter := state()
	r.Equal(workerBoot, workerAfter)
	r.Equal(boots, bootsAfter, "a refused process is not recorded")

	connect(last)
	connect(last)
	connect("") // an agent too old to send a boot ID records nothing

	otherKeys, otherUID := e.newAgent("other")
	_ = e.reconnectBoot(otherKeys, otherUID, uuid.NewString(), "boot").CloseNow()

	clock.Advance(wait - 1500*time.Millisecond)
	r.Equal(2*time.Second, e.refuseBoot(keys, agentUID, "one-too-many"), "rounded up")
	clock.Advance(2 * time.Second)
	connect("one-too-many")
	e.refuseBoot(keys, agentUID, "yet-another")

	// The agents whose allowance is full again are forgotten.
	r.Equal(2, e.handler.BootLimitLen())
	clock.Advance(2 * agentws.NewBootWindow)
	_ = e.reconnectBoot(otherKeys, otherUID, uuid.NewString(), "boot-2").CloseNow()
	r.Equal(1, e.handler.BootLimitLen())
}

// TestLiveProcessKeepsItsLeaseInAFlood: a flood of new processes on its
// identity does not free the lease of a live one.
func TestLiveProcessKeepsItsLeaseInAFlood(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	timeout := 1500 * time.Millisecond
	// A fixed clock: on a slow runner the flood takes long enough for the
	// allowance of new processes to refill.
	clock := &testClock{now: time.Now()}
	e := newEnvConfigured(t, nil, func(h *agentws.Handler) {
		signOfLife(timeout)(h)
		h.SetBootClock(clock.Now)
	})
	drainOnCleanup(t, e)

	check := e.createCheck("web", []string{testRegion})
	conn, keys, enrolled := e.enrollBoot(e.mintToken(), "dc1-agent", &websocket.DialOptions{}, "live")
	live := startProcess(t, conn)
	jobs := live.claim()
	r.Len(jobs, 1)

	for i := range agentws.NewBootBurst {
		startProcess(t, e.reconnectBoot(keys, enrolled.AgentUID, uuid.NewString(), fmt.Sprintf("flood-%d", i)))
	}

	e.refuseBoot(keys, enrolled.AgentUID, "one-too-many")
	time.Sleep(timeout + 500*time.Millisecond)

	r.NotNil(e.boot(enrolled.AgentUID, "live"))
	r.Equal("live", *e.jobFor(check.UID).LeaseBootID)
	r.Equal(agentcrypto.MsgTypeAck, live.submit(&jobs[0]).Type)
}

// TestSignOfLifeCrossesReplicas: on Postgres, the process that must prove it is
// alive is connected to another replica.
//
//nolint:paralleltest // embedded Postgres on a fixed port
func TestSignOfLifeCrossesReplicas(t *testing.T) {
	ctx := t.Context()
	r := require.New(t)
	svc, org := newSharedIdentityPostgres(t)

	timeout := 1500 * time.Millisecond
	replicaA := newPostgresReplica(t, svc, org, timeout)
	replicaB := newPostgresReplica(t, svc, org, timeout)

	// connected enrolls an agent of its own region with one leased job, held by
	// boot-1 on replica A.
	//
	//nolint:contextcheck // the env helpers run on the test's context
	connected := func(region string) (*websocket.Conn, *agentcrypto.AgentKeys, string, string) {
		keys, keyErr := agentcrypto.GenerateAgentKeys()
		r.NoError(keyErr)

		agent := models.NewAgent(org.UID, region, region, keys.Ed25519PublicKey, keys.X25519Recipient,
			"fp-"+uuid.NewString()[:8])
		_, insertErr := svc.DB().NewInsert().Model(agent).Exec(ctx)
		r.NoError(insertErr)

		check := models.NewCheck(org.UID, "web-"+region[1:], "http")
		check.Config = models.JSONMap{"url": "https://acme.com"}
		check.Regions = []string{region}
		r.NoError(svc.CreateCheck(ctx, check))

		conn := replicaA.reconnectBoot(keys, agent.UID, "n1", "boot-1")
		r.Len(roundTrip(t, conn, agentcrypto.ClientFrame{
			Type: agentcrypto.MsgTypeClaim, ID: "c1", MaxJobs: 5,
		}).Jobs, 1)

		return conn, keys, agent.UID, check.UID
	}
	leased := func(checkUID string) bool {
		job := new(models.CheckJob)
		r.NoError(svc.DB().NewSelect().Model(job).Where("check_uid = ?", checkUID).Scan(ctx))

		return job.LeaseToken != nil
	}

	aliveConn, aliveKeys, aliveUID, aliveCheck := connected("@dc1")
	startProcess(t, aliveConn)

	_, silentKeys, silentUID, silentCheck := connected("@dc2")

	startProcess(t, replicaB.reconnectBoot(aliveKeys, aliveUID, "n2", "boot-2"))
	startProcess(t, replicaB.reconnectBoot(silentKeys, silentUID, "n2", "boot-2"))

	// The silent one connected last: once its lease is freed, the wait of the
	// other one is over too.
	r.Eventually(func() bool { return !leased(silentCheck) }, 10*time.Second, 50*time.Millisecond)
	r.True(leased(aliveCheck), "the pong went through replica A")
}

func newSharedIdentityPostgres(t *testing.T) (*postgres.Service, *models.Organization) {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping embedded-postgres test in -short mode")
	}

	ctx := t.Context()

	svc, err := postgres.New(ctx, &postgres.Config{Embedded: true, Port: portSharedIdentityPG, RunMode: "test"})
	if err != nil {
		testsupport.PostgresUnavailable(t, err)
	}

	t.Cleanup(func() { _ = svc.Close() })

	if initErr := svc.Initialize(ctx); initErr != nil {
		testsupport.PostgresInitFailed(t, initErr)
	}

	org := models.NewOrganization("acme", "Acme")
	require.NoError(t, svc.CreateOrganization(ctx, org))

	return svc, org
}

func newPostgresReplica(
	t *testing.T, svc *postgres.Service, org *models.Organization, timeout time.Duration,
) *env {
	t.Helper()

	bunDB := svc.DB()

	events, err := notifier.NewPgEventNotifier(bunDB,
		fmt.Sprintf("postgres://postgres:postgres@localhost:%d/solidping_test?sslmode=disable", portSharedIdentityPG), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = events.Close() })

	checkJobSvc := checkjobsvc.NewService(bunDB)
	workersSvc := workers.NewService(svc, checkJobSvc,
		incidents.NewService(svc, jobsvc.NewService(bunDB, svc, events, nil), clock.Real{}, nil), scheduling.Params{})

	handler := agentws.NewHandler(&config.Config{}, svc, checkJobSvc, workersSvc, nil, events, nil, nil)
	handler.SetSignOfLifeTimeout(timeout)

	router := httpx.New()
	router.GET("/api/v1/agent/ws", handler.Serve)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	replica := &env{t: t, server: server, org: org, handler: handler}
	drainOnCleanup(t, replica)

	return replica
}
