package agentws

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/fclairamb/solidping/server/internal/agentboots"
	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// The processes behind one agent identity (spec 2026-12-30-01).
//
// An agent sends a random boot ID, once per process. A new one usually means
// the agent restarted, and the leases of the process it replaces are freed so
// its jobs run at once. But two live processes can also share the same keys (a
// copied data volume, a second container started by mistake), and a rolling
// update starts the new process before the old one stops. So when another
// process still has an open connection, it is asked for a sign of life first:
// every replica pings the connections it holds for the agent, and only the
// processes that stay silent lose their leases.

const (
	// eventAgentProbe asks every replica to check that the connections it holds
	// for an agent (the payload, its UID) are alive.
	eventAgentProbe = "agent.probe"
	// defaultSignOfLifeTimeout is how long a new process waits for a sign of
	// life of the others before their leases are freed. Neither its hello nor
	// its claims wait.
	defaultSignOfLifeTimeout = 5 * time.Second
	// sharedChecksPerOverlap is how many times per overlap threshold a
	// connection looks for a second live process.
	sharedChecksPerOverlap = 4
)

// bootSession is the process side of one agent connection.
type bootSession struct {
	conn    *checkjobsvc.BootConnection
	outcome *checkjobsvc.BootOutcome
	// probeRequests carries the eventAgentProbe payloads since before the
	// connection was recorded.
	probeRequests <-chan string
}

// registerBoot records the connection of an agent process and frees the leases
// of the process it replaces, when it is known to be gone. A failure only
// costs the wait for lease expiry, so the connection goes on.
func (h *Handler) registerBoot(ctx context.Context, boot *checkjobsvc.BootConnection) *checkjobsvc.BootOutcome {
	outcome, err := h.checkJobSvc.ReleaseLeasesOnNewBoot(ctx, boot)
	if err != nil {
		h.logger.WarnContext(ctx, "failed to release the leases of a previous agent process",
			"error", err, logKeyAgent, boot.AgentUID)

		return &checkjobsvc.BootOutcome{}
	}

	h.logBootRelease(ctx, boot, outcome.Released)

	return outcome
}

func (h *Handler) logBootRelease(ctx context.Context, boot *checkjobsvc.BootConnection, released int) {
	if released > 0 {
		h.logger.InfoContext(ctx, "released the leases of a previous agent process",
			logKeyAgent, boot.AgentUID, "worker", boot.WorkerUID, "released", released)
	}
}

// closeBoot records that the connection closed. It runs on a context that
// survives the connection's. Best effort: a connection left open in the
// database only makes the next process wait for a sign of life.
func (h *Handler) closeBoot(ctx context.Context, boot *checkjobsvc.BootConnection) {
	if boot.BootID == "" {
		return
	}

	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connectionEventTimeout)
	defer cancel()

	_ = agentboots.Disconnect(closeCtx, h.dbService.DB(), boot.AgentUID, boot.BootID, boot.ConnID)
}

// releaseSilentBoots asks the processes that had an open connection when this
// new one connected for a sign of life, then frees the leases of those that
// gave none. It runs next to the connection's loop and ends with it: the leases
// then expire normally.
func (h *Handler) releaseSilentBoots(
	ctx context.Context, boot *checkjobsvc.BootConnection, outcome *checkjobsvc.BootOutcome,
	outbound chan<- agentcrypto.ServerFrame,
) {
	if len(outcome.Unproven) == 0 {
		return
	}

	_ = h.events.Notify(ctx, eventAgentProbe, boot.AgentUID)

	timer := time.NewTimer(h.signOfLifeTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}

	released, err := h.checkJobSvc.ReleaseSilentBootLeases(ctx, boot, outcome)
	if err != nil {
		h.logger.WarnContext(ctx, "failed to release the leases of a silent agent process",
			"error", err, logKeyAgent, boot.AgentUID)

		return
	}

	h.logBootRelease(ctx, boot, released)

	if released == 0 {
		return
	}

	// The agent already claimed, and was told to come back much later.
	select {
	case outbound <- agentcrypto.ServerFrame{Type: agentcrypto.MsgTypeJobsAvailable}:
	case <-ctx.Done():
	}
}

// answerProbeRequests runs for the life of a connection: it checks that the
// agent is alive whenever another process connects under the same identity,
// possibly through another replica.
func (h *Handler) answerProbeRequests(
	ctx context.Context, conn *websocket.Conn, live *liveness, boot *checkjobsvc.BootConnection,
	requests <-chan string,
) {
	if boot.BootID == "" {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case agentUID, ok := <-requests:
			if !ok {
				return
			}

			if agentUID == boot.AgentUID {
				// On its own goroutine: the next request must get its own,
				// later, sign of life.
				go h.proveAlive(ctx, conn, live, boot)
			}
		}
	}
}

// proveAlive pings the agent and, on a pong or anything else it sends, records
// that its process is alive.
func (h *Handler) proveAlive(
	ctx context.Context, conn *websocket.Conn, live *liveness, boot *checkjobsvc.BootConnection,
) {
	heard := live.next()

	go func() {
		// See pingWriteBudget: a write cut short closes the socket.
		pingCtx, cancel := context.WithTimeout(ctx, max(h.signOfLifeTimeout, pingWriteBudget))
		defer cancel()

		_ = conn.Ping(pingCtx)
	}()

	timer := time.NewTimer(h.signOfLifeTimeout)
	defer timer.Stop()

	select {
	case <-heard:
		_ = agentboots.Touch(ctx, h.dbService.DB(), boot.AgentUID, boot.BootID)
	case <-timer.C:
	case <-ctx.Done():
	}
}

// touchAgent records that the agent was heard from, and warns when two live
// processes share its identity. Best effort, like every last-seen write.
func (h *Handler) touchAgent(ctx context.Context, state *connState) {
	now := time.Now()

	_ = h.dbService.UpdateAgentLastSeen(ctx, state.agent.UID, now)

	if state.bootID == "" {
		return
	}

	_ = agentboots.Touch(ctx, h.dbService.DB(), state.agent.UID, state.bootID)

	if now.Sub(state.sharedCheckedAt) < h.sharedOverlap/sharedChecksPerOverlap {
		return
	}

	state.sharedCheckedAt = now

	h.warnOnSharedIdentity(ctx, state, now)
}

// warnOnSharedIdentity logs, at most once per agent per hour, that two live
// processes use the identity of the agent.
func (h *Handler) warnOnSharedIdentity(ctx context.Context, state *connState, now time.Time) {
	agentUID := state.agent.UID

	boots, err := agentboots.List(ctx, h.dbService.DB(), agentUID)
	if err != nil {
		h.logger.DebugContext(ctx, "could not check for a shared agent identity", logKeyAgent, agentUID, "error", err)

		return
	}

	shared := agentboots.FindShared(
		boots[agentUID], regions.LivenessWindow(state.agent.MaxIdleSeconds()), h.sharedOverlap, now)
	if shared == nil {
		return
	}

	if ok, suppressed := h.sharedWarn.Allow(agentUID); ok {
		h.logger.WarnContext(ctx, "two processes use the identity of this agent: enroll the second one separately",
			logKeyAgent, agentUID, "region", state.agent.Region, "since", shared.Since,
			"boot_id", shared.OlderBootID, "second_boot_id", shared.NewerBootID, "suppressed", suppressed)
	}
}

// processConns holds the current connection of each agent process on this
// replica.
//
// A process keeps one connection. When it opens another it has given the
// previous one up, but over a link that broke without a word (a phone that
// slept or changed network) the server would hold that one until its keepalive
// or TCP gave up, and then report a healthy agent as disconnected by an error.
// Two processes that share an identity have different boot IDs, so neither ever
// closes the other's connection.
type processConns struct {
	mu      sync.Mutex
	current map[processKey]chan struct{}
}

type processKey struct {
	agentUID, bootID string
}

func newProcessConns() *processConns {
	return &processConns{current: map[processKey]chan struct{}{}}
}

// replace makes the caller's connection the current one of its process and
// tells the previous one. It returns the channel that closes when the caller's
// connection is replaced in turn, and the function that forgets it. An agent
// that sends no boot ID is not tracked.
func (p *processConns) replace(agentUID, bootID string) (<-chan struct{}, func()) {
	if bootID == "" {
		return nil, func() {}
	}

	key := processKey{agentUID: agentUID, bootID: bootID}
	replaced := make(chan struct{})

	p.mu.Lock()
	defer p.mu.Unlock()

	if previous, ok := p.current[key]; ok {
		close(previous)
	}

	p.current[key] = replaced

	return replaced, func() {
		p.mu.Lock()
		defer p.mu.Unlock()

		if p.current[key] == replaced {
			delete(p.current, key)
		}
	}
}
