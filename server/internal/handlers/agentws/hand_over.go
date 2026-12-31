package agentws

import (
	"context"
	"database/sql"
	"errors"
	"time"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/handlers/checkrunnow"
	"github.com/fclairamb/solidping/server/internal/prommetrics"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// handOverRefusedRun gives a run that the agent refused because of its own
// network setting to another online agent of the location that may reach the
// target (spec 2026-12-31-01). The refusal says nothing about the target, so
// nothing is saved. It returns false when the result must be saved as usual:
// it is no such refusal, no other agent fits, or the lease is gone.
func (h *Handler) handOverRefusedRun(
	ctx context.Context, state *connState, job *models.CheckJob, frame *agentcrypto.ClientFrame,
) bool {
	if !deniedByEgress(frame) || !mayHandOver(state, job, frame) {
		return false
	}

	target, err := h.handOverTarget(ctx, state, job)
	if err != nil {
		h.logger.WarnContext(ctx, "could not look for an agent to hand a refused run over to",
			logKeyAgent, state.agent.UID, "check_uid", job.CheckUID, "error", err)

		return false
	}

	if target == nil {
		return false
	}

	handedOver, err := h.checkJobSvc.HandOver(ctx, resultLease(state, frame), target.UID)
	if err != nil {
		h.logger.WarnContext(ctx, "could not hand a refused run over",
			logKeyAgent, state.agent.UID, "check_uid", job.CheckUID, "error", err)

		return false
	}

	if !handedOver {
		return false
	}

	prommetrics.RecordAgentRunHandover()
	h.logger.DebugContext(ctx, "run refused by the agent's network setting handed over to another agent",
		logKeyAgent, state.agent.UID, "to_worker", target.Slug, "check_uid", job.CheckUID, "job_uid", job.UID)

	// The signal of "Run now": the other agent claims now, not at its next poll.
	checkrunnow.Hint(ctx, h.events, job.CheckUID)

	return true
}

// deniedByEgress reports whether the agent's egress policy refused the target.
func deniedByEgress(frame *agentcrypto.ClientFrame) bool {
	denied, ok := frame.Output[egress.OutputKeyDenied].(bool)

	return ok && denied
}

// resultLease is the lease a result frame was produced under.
func resultLease(state *connState, frame *agentcrypto.ClientFrame) checkjobsvc.Lease {
	return checkjobsvc.Lease{JobUID: frame.JobUID, WorkerUID: state.workerUID, Token: frame.LeaseToken}
}

// mayHandOver reports whether the job itself may move to another agent. The
// lease is checked again by the update that moves it.
func mayHandOver(state *connState, job *models.CheckJob, frame *agentcrypto.ClientFrame) bool {
	holdsLease := job.LeaseWorkerUID != nil && *job.LeaseWorkerUID == state.workerUID &&
		(frame.LeaseToken == "" || (job.LeaseToken != nil && *job.LeaseToken == frame.LeaseToken))

	return holdsLease &&
		!state.agent.IsSystem() &&
		job.AgentUID == nil && job.StepRunUID == nil &&
		// Handed over already. Kept for this agent: every agent asked refused.
		// Kept for another one: it let the run go past the margin, and would
		// again, so the refusal has to be saved for the run to end.
		job.StickyWorkerUID == nil &&
		// Another agent would look at another machine.
		!checkagent.LooksAtItsAgent(job.Type, job.Config)
}

// handOverTarget is the worker of the online agent of the location with the
// widest network access, among those that can run the job and reach something
// this agent does not. Nil when there is none.
func (h *Handler) handOverTarget(
	ctx context.Context, state *connState, job *models.CheckJob,
) (*models.Worker, error) {
	own, err := h.dbService.GetWorkerBySlug(ctx, agentcrypto.WorkerSlug(state.agent.UID))
	if err != nil {
		return nil, err
	}

	candidates, err := h.dbService.ListActiveAgentsByRegion(ctx, state.agent.OrgUID(), state.agent.Region)
	if err != nil {
		return nil, err
	}

	var (
		best      *models.Worker
		bestReach networkReach
	)

	ownReach, now := reachOf(own.AgentLANAccess), time.Now()

	for _, agent := range candidates {
		if agent.UID == state.agent.UID ||
			!regions.IsAgentLive(agent.Status, agent.LastSeenAt, agent.MaxIdleSeconds(), now) {
			continue
		}

		worker, err := h.dbService.GetWorkerBySlug(ctx, agentcrypto.WorkerSlug(agent.UID))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			return nil, err
		}

		reach := reachOf(worker.AgentLANAccess)
		if !reach.allowsMoreThan(&ownReach) || !canRunJob(agent, worker, job) {
			continue
		}

		if best == nil || reach.width() > bestReach.width() {
			best, bestReach = worker, reach
		}
	}

	return best, nil
}

// canRunJob reports whether the agent's claim would be handed the job, and the
// job dispatched to it.
func canRunJob(agent *models.Agent, worker *models.Worker, job *models.CheckJob) bool {
	capabilities, described := worker.Capabilities, false
	if agent.Description != nil {
		capabilities, described = agent.Description.CapabilitySet(), true
	}

	// CapabilityReasons gives the benefit of the doubt to an agent that never
	// reported its types; its claims do not, so neither does this.
	return checkjobsvc.AgentRuns(job.Type, capabilities, described) &&
		agentRunsJob(capabilities, job) &&
		len(checkagent.CapabilityReasons(agent, &checkagent.Subject{
			CheckType: job.Type, Capabilities: capabilities, Described: described, Sealed: job.ConfigSealed,
		})) == 0
}

// freeStickyJob lets any agent of the location take the next run of a job kept
// for one agent, when that agent refused this run too, or let another one take
// it. Written while the lease is still held; best effort.
func (h *Handler) freeStickyJob(
	ctx context.Context, state *connState, job *models.CheckJob, frame *agentcrypto.ClientFrame,
) {
	if state.agent.IsSystem() || job.StickyWorkerUID == nil ||
		(*job.StickyWorkerUID == state.workerUID && !deniedByEgress(frame)) {
		return
	}

	if err := h.checkJobSvc.SetStickyWorker(ctx, resultLease(state, frame), nil); err != nil {
		h.logger.WarnContext(ctx, "could not free a job kept for one agent",
			logKeyAgent, state.agent.UID, "check_uid", job.CheckUID, "error", err)
	}
}

// freeStickyLocation shares the work of a location again after the network
// access of one of its agents changed. Best effort.
func (h *Handler) freeStickyLocation(ctx context.Context, agent *models.Agent) {
	if _, err := h.checkJobSvc.ClearStickyLocation(ctx, agent.OrgUID(), agent.Region); err != nil {
		h.logger.WarnContext(ctx, "could not free the jobs kept for one agent of the location",
			logKeyAgent, agent.UID, "error", err)
	}
}
