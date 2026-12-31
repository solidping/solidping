package agentws

import (
	"log/slog"
	"time"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

// SetLogger swaps the handler's logger so external tests can assert on what
// the connection path logs (e.g. the keepalive `stale` WARN).
func (h *Handler) SetLogger(logger *slog.Logger) {
	h.logger = logger
}

// SetRejectWarn swaps the "agent result rejected" throttle, so a test can
// drive its clock.
func (h *Handler) SetRejectWarn(throttle *agentcrypto.DeprecationThrottle) {
	h.rejectWarn = throttle
}

// RejectWarnLen returns how many keys the "agent result rejected" throttle
// tracks.
func (h *Handler) RejectWarnLen() int {
	return h.rejectWarn.Len()
}

// SetRefusalClock rebuilds the "agent connection refused" throttles on now,
// with the production interval and caps.
func (h *Handler) SetRefusalClock(now func() time.Time) {
	h.refusals.known = agentcrypto.NewDeprecationThrottleWith(agentcrypto.DefaultDeprecationLogInterval, 0, now)
	h.refusals.unclaimed = agentcrypto.NewDeprecationThrottleWith(
		agentcrypto.DefaultDeprecationLogInterval, maxUnclaimedRefusals, now)
}

// SetRotationTTL shortens the sealing key rotation challenge's lifetime.
func (h *Handler) SetRotationTTL(ttl time.Duration) {
	h.rotationTTL = ttl
}

// SetKeyStrength swaps the sealing key ranking (part C adds the stronger
// kind; until then a test ranks keys itself).
func (h *Handler) SetKeyStrength(strength func(recipient string) (int, error)) {
	h.keyStrength = strength
}

// SetSignOfLifeTimeout overrides how long a new agent process waits for a sign
// of life of the others.
func (h *Handler) SetSignOfLifeTimeout(d time.Duration) {
	h.signOfLifeTimeout = d
}

// SetSharedOverlap overrides how long two processes must be seen side by side
// before the identity counts as shared.
func (h *Handler) SetSharedOverlap(d time.Duration) {
	h.sharedOverlap = d
}

// EventAgentProbe is the event that asks for a sign of life.
const EventAgentProbe = eventAgentProbe

// WrapServices swaps the check job service and the notifier for what wrap
// returns, so a test can intercept their calls.
func (h *Handler) WrapServices(
	wrap func(checkjobsvc.Service, notifier.EventNotifier) (checkjobsvc.Service, notifier.EventNotifier),
) {
	h.checkJobSvc, h.events = wrap(h.checkJobSvc, h.events)
}

// ShortProcessID exposes shortProcessID.
func ShortProcessID(bootID string) string {
	return shortProcessID(bootID)
}

// SetBootClock rebuilds the limit of new agent processes on now.
func (h *Handler) SetBootClock(now func() time.Time) {
	h.bootLimit = newBootLimiter(now)
}

// BootLimitLen returns how many agents the limit of new processes tracks.
func (h *Handler) BootLimitLen() int {
	h.bootLimit.mu.Lock()
	defer h.bootLimit.mu.Unlock()

	return len(h.bootLimit.agents)
}

// The limit of new processes per agent.
const (
	NewBootBurst  = newBootBurst
	NewBootWindow = newBootWindow
)

// CompareReach reports whether one allows something other does not, and whether
// it is the wider of the two.
func CompareReach(one, other *models.AgentLANAccess) (bool, bool) {
	left, right := reachOf(one), reachOf(other)

	return left.allowsMoreThan(&right), left.width() > right.width()
}
