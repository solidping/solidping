package agentws

import (
	"context"
	"math"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/fclairamb/solidping/server/internal/agentboots"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
)

// How often one agent may connect with a boot ID the server does not know:
// newBootBurst at once, refilled over newBootWindow. A container that restarts
// in a loop is far below (Docker and Kubernetes back off to one restart per
// minute or less).
const (
	newBootBurst  = 30
	newBootWindow = 10 * time.Minute
)

// bootLimiter limits the new processes of each agent. It is per replica, and
// only sees agents whose signature was checked, so its size is bounded by the
// agents that restarted in the last newBootWindow or so.
type bootLimiter struct {
	now func() time.Time

	mu      sync.Mutex
	agents  map[string]*rate.Limiter
	sweptAt time.Time
}

func newBootLimiter(now func() time.Time) *bootLimiter {
	return &bootLimiter{now: now, agents: map[string]*rate.Limiter{}, sweptAt: now()}
}

// take counts a new process of the agent. It returns 0 when the process may
// connect, else how long until the next one may.
func (l *bootLimiter) take(agentUID string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()

	if now.Sub(l.sweptAt) >= newBootWindow {
		l.sweptAt = now

		for uid, limiter := range l.agents {
			if limiter.TokensAt(now) >= newBootBurst {
				delete(l.agents, uid)
			}
		}
	}

	const every = newBootWindow / newBootBurst

	limiter := l.agents[agentUID]
	if limiter == nil {
		limiter = rate.NewLimiter(rate.Every(every), newBootBurst)
		l.agents[agentUID] = limiter
	}

	if limiter.AllowN(now, 1) {
		return 0
	}

	return time.Duration((1 - limiter.TokensAt(now)) * float64(every))
}

// newBootRetryAfter returns the Retry-After, in seconds, of a reconnect whose
// process is one too many, 0 when it may go on. A known process is never
// limited, so an agent recovers from a network blip at once. Neither is a
// connection without a usable boot ID: it records nothing.
func (h *Handler) newBootRetryAfter(ctx context.Context, agentUID, bootID string) int {
	if !checkjobsvc.ValidBootID(bootID) {
		return 0
	}

	// A failed lookup counts as a new process: the agent works without the
	// tracking of its processes, and stays limited.
	if known, err := agentboots.Known(ctx, h.dbService.DB(), agentUID, bootID); err == nil && known {
		return 0
	}

	return int(math.Ceil(h.bootLimit.take(agentUID).Seconds()))
}
