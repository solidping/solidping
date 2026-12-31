package agentws

import (
	"context"
	"net/netip"
	"slices"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// maxReportedNetworks bounds a reported list: the frame is untrusted input.
const maxReportedNetworks = 256

// lanAccessOf checks an agent's report of the networks its checks may
// reach. Nil when it sent none, or one that makes no sense: "not reported".
func lanAccessOf(frame *agentcrypto.ClientFrame) *models.AgentLANAccess {
	report := frame.LANAccess
	if report == nil {
		return nil
	}

	access := &models.AgentLANAccess{Mode: report.Mode, Networks: []string{}}

	switch config.LANAccessMode(report.Mode) {
	case config.LANAccessAll, config.LANAccessDefaultAll:
		return access
	case config.LANAccessList:
	default:
		return nil
	}

	if len(report.Networks) == 0 || len(report.Networks) > maxReportedNetworks {
		return nil
	}

	for _, entry := range report.Networks {
		if entry == config.AllowedPublic || entry == config.AllowedPrivate {
			access.Networks = append(access.Networks, entry)

			continue
		}

		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return nil
		}

		access.Networks = append(access.Networks, prefix.String())
	}

	return access
}

// recordLANAccess stores what the agent reported on its workers row, once per
// connection and again when it changes. A description, or the first claim of
// an agent that sends none, without a report means an agent that went back to
// a version that has none: the stored one is forgotten. Best effort: a failure
// is logged. Informational only: no frame carries it back to an agent.
func (h *Handler) recordLANAccess(ctx context.Context, state *connState, frame *agentcrypto.ClientFrame) {
	if state.workerUID == "" {
		return
	}

	full := frame.Type == agentcrypto.MsgTypeDescribe || (frame.Version != "" && !state.described)
	if !full && frame.LANAccess == nil {
		return
	}

	access := lanAccessOf(frame)
	if state.lanStored && sameLANAccess(state.lanAccess, access) {
		return
	}

	changed := h.lanAccessChanged(ctx, state, access)

	query := h.dbService.DB().NewUpdate().Model((*models.Worker)(nil)).Where("uid = ?", state.workerUID)
	if access == nil {
		query = query.Set("agent_lan_access = NULL")
	} else {
		query = query.Set("agent_lan_access = ?", access)
	}

	if _, err := query.Exec(ctx); err != nil {
		h.logger.WarnContext(ctx, "could not record the agent's local network access",
			logKeyAgent, state.agent.UID, "error", err)

		return
	}

	state.lanStored, state.lanAccess = true, access

	if changed {
		h.freeStickyLocation(ctx, state.agent)
	}
}

// lanAccessChanged reports whether an org agent reports another access than
// the stored one. True when the stored one cannot be read.
func (h *Handler) lanAccessChanged(ctx context.Context, state *connState, access *models.AgentLANAccess) bool {
	if state.agent.IsSystem() {
		return false
	}

	worker, err := h.dbService.GetWorkerBySlug(ctx, agentcrypto.WorkerSlug(state.agent.UID))

	return err != nil || !sameLANAccess(worker.AgentLANAccess, access)
}

func sameLANAccess(stored, reported *models.AgentLANAccess) bool {
	if stored == nil || reported == nil {
		return stored == reported
	}

	return stored.Mode == reported.Mode && slices.Equal(stored.Networks, reported.Networks)
}
