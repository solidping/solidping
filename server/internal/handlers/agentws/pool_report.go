package agentws

import (
	"context"
	"time"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// maxReportedPool bounds a reported pool size: the frame is untrusted input,
// and an absurd value would only make the agent's region look oversized.
const maxReportedPool = 100_000

// sanePoolReport checks an agent's pool report (untrusted input) and clamps
// its reserve into [0, size−1], as the worker itself does. ok is false for a
// report that cannot be a real pool: it is then ignored.
func sanePoolReport(report *agentcrypto.PoolReport) (agentcrypto.PoolReport, bool) {
	if report == nil || report.Size <= 0 || report.Size > maxReportedPool {
		return agentcrypto.PoolReport{}, false
	}

	sane := agentcrypto.PoolReport{
		Size:             report.Size,
		FastLaneReserved: min(max(report.FastLaneReserved, 0), report.Size-1),
	}

	if report.MaxPoolHint != nil && *report.MaxPoolHint >= 0 {
		hint := min(*report.MaxPoolHint, maxReportedPool)
		sane.MaxPoolHint = &hint
	}

	return sane, true
}

// recordAgentCapacityAndStart stores the runner pool an agent reported on its
// workers row (spec 2026-12-08-01), where the daily scheduling review reads the
// capacity of every worker, and when it started (agent_start.go), in one write.
// The pool is written once per connection and again when it changes; a frame
// without one (an older agent, or a claim that does not repeat it) leaves the
// stored one as it is. Best effort: a failure is logged.
func (h *Handler) recordAgentCapacityAndStart(
	ctx context.Context, state *connState, frame *agentcrypto.ClientFrame,
) {
	if state.workerUID == "" {
		return
	}

	report, hasPool := sanePoolReport(frame.Pool)
	writePool := hasPool && (state.poolStored == nil || !samePool(state.poolStored, &report))
	writeStart := frame.Type == agentcrypto.MsgTypeDescribe && !state.startStored

	if !writePool && !writeStart {
		return
	}

	query := h.dbService.DB().NewUpdate().Model((*models.Worker)(nil)).Where("uid = ?", state.workerUID)

	if writePool {
		query = query.Set("pool_size = ?", report.Size).
			Set("fast_lane_reserved = ?", report.FastLaneReserved).
			Set("max_pool_hint = ?", report.MaxPoolHint)
	}

	if writeStart {
		startedAt, reason := agentStart(frame, time.Now())
		query = query.Set("started_at = ?", startedAt).Set("start_reason = ?", reason)
	}

	if _, err := query.Exec(ctx); err != nil {
		h.logger.WarnContext(ctx, "could not record the agent's pool and start",
			logKeyAgent, state.agent.UID, "error", err)

		return
	}

	if writePool {
		state.poolStored = &report
	}

	state.startStored = state.startStored || writeStart
}

func samePool(stored, report *agentcrypto.PoolReport) bool {
	if stored.Size != report.Size || stored.FastLaneReserved != report.FastLaneReserved {
		return false
	}

	if stored.MaxPoolHint == nil || report.MaxPoolHint == nil {
		return stored.MaxPoolHint == report.MaxPoolHint
	}

	return *stored.MaxPoolHint == *report.MaxPoolHint
}
