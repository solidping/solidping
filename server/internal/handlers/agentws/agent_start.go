package agentws

import (
	"context"
	"time"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// maxReportedUptime bounds a reported uptime, which is untrusted input.
const maxReportedUptime = 50 * 365 * 24 * time.Hour

// agentStart returns when and why the agent of a describe frame received at now
// started, nil for what it does not say. Both are stored even when nil: unlike
// its other reports, the start of a previous process is wrong, not just old.
func agentStart(frame *agentcrypto.ClientFrame, now time.Time) (*time.Time, *string) {
	uptime := frame.UptimeSeconds
	if uptime == nil || *uptime < 0 || *uptime > int64(maxReportedUptime/time.Second) {
		return nil, nil
	}

	startedAt := now.Add(-time.Duration(*uptime) * time.Second)

	if !models.ValidStartReason(frame.StartReason) {
		return &startedAt, nil
	}

	return &startedAt, &frame.StartReason
}

// forgetAgentStart clears the stored start of an agent that no longer reports it.
func (h *Handler) forgetAgentStart(ctx context.Context, state *connState) {
	_, err := h.dbService.DB().NewUpdate().
		Model((*models.Worker)(nil)).
		Set("started_at = NULL").
		Set("start_reason = NULL").
		Where("uid = ?", state.workerUID).
		Exec(ctx)
	if err != nil {
		h.logger.WarnContext(ctx, "could not forget the agent's start", logKeyAgent, state.agent.UID, "error", err)
	}
}
