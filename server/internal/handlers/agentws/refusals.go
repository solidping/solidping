package agentws

import (
	"context"
	"net/http"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// Reasons a reconnect is refused, as logged. Fixed strings: they are part of
// the throttle key.
const (
	refusalMalformed    = "malformed"
	refusalUnknown      = "unknown"
	refusalRevoked      = "revoked"
	refusalClockSkew    = "clock skew"
	refusalReplayed     = "replayed nonce"
	refusalBadSignature = "bad signature"
	refusalTooManyBoots = "too many new processes"
)

// maxUnclaimedRefusals caps how many agent UIDs that name no agent the refusal
// log tracks, and so how many lines a caller inventing UIDs can write per
// interval. The refusals past it are added to a later line's suppressed count.
const maxUnclaimedRefusals = 64

// refusalLog throttles the "agent connection refused" WARN: a refused agent
// dials forever, so each (agent, reason) is logged at once, then at most once
// per interval with the count of the refusals in between.
type refusalLog struct {
	// known is keyed on agents of the database.
	known *agentcrypto.DeprecationThrottle
	// unclaimed is keyed on what the caller sent, before any authentication.
	// It is separate, and small, so that invented UIDs can neither flood the
	// log nor push out the refusals of real agents.
	unclaimed *agentcrypto.DeprecationThrottle
}

func newRefusalLog() refusalLog {
	return refusalLog{
		known: agentcrypto.NewDeprecationThrottle(agentcrypto.DefaultDeprecationLogInterval),
		unclaimed: agentcrypto.NewDeprecationThrottleWith(
			agentcrypto.DefaultDeprecationLogInterval, maxUnclaimedRefusals, nil),
	}
}

// refusal is one refused reconnect.
type refusal struct {
	status int
	code   base.ErrorCode
	reason string
	detail string
	// agentUID is a canonical UUID, or empty when the caller sent none: a
	// malformed value is never logged.
	agentUID string
}

// refuseReconnect logs a refused reconnect (throttled) and answers it.
func (h *Handler) refuseReconnect(ctx context.Context, writer http.ResponseWriter, ref *refusal) error {
	throttle := h.refusals.known
	if ref.reason == refusalUnknown || ref.reason == refusalMalformed {
		throttle = h.refusals.unclaimed
	}

	if ok, suppressed := throttle.Allow(ref.agentUID + "|" + ref.reason); ok {
		h.logger.WarnContext(ctx, "agent connection refused",
			"agent", ref.agentUID, "reason", ref.reason, "status", ref.status, "suppressed", suppressed)
	}

	return h.WriteError(writer, ref.status, ref.code, ref.detail)
}
