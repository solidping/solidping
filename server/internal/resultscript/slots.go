package resultscript

import (
	"context"
	"math"
	"slices"
	"sync"
	"time"
)

const (
	// maxConcurrent caps the result scripts a process runs at once: each one
	// is a process of its own.
	maxConcurrent = 4
	// maxPerOrg caps those of one organization, so that it never holds every
	// slot of a process it shares.
	maxPerOrg = 2
	// maxWaitingPerOrg is how many results of one organization may wait for a
	// slot. One more is refused at once, instead of holding its HTTP request or
	// its runner for slotWait.
	maxWaitingPerOrg = 20
	// slotWait is how long a result waits for its turn.
	slotWait = 10 * time.Second
)

//nolint:gochecknoglobals // Process-wide limit.
var slots = newSlotPool(maxConcurrent, maxPerOrg, maxWaitingPerOrg)

// SetOneOrganization lifts the limits per organization when this process only
// serves one, as the agent of a private location does, and puts them back when
// it does not. A process shares its slots until told otherwise: the server, its
// workers and a system agent all run the checks of every organization.
func SetOneOrganization(only bool) {
	if only {
		slots.setLimits(maxConcurrent, math.MaxInt)
	} else {
		slots.setLimits(maxPerOrg, maxWaitingPerOrg)
	}
}

// PerOrganization is how many scripts of one organization run at once in this
// process: starting more of them together only makes them wait.
func PerOrganization() int {
	slots.mu.Lock()
	defer slots.mu.Unlock()

	return slots.perOrg
}

// slotPool hands the slots out to the waiting organizations in turn, whatever
// the number of results each one has waiting.
type slotPool struct {
	mu         sync.Mutex
	free       int
	perOrg     int
	maxWaiting int
	// running counts the slots each organization holds, and waiting holds its
	// queue. Neither keeps an entry for an organization that has none.
	running map[string]int
	waiting map[string][]*slotWaiter
	// turns lists the organizations of waiting, the next one to serve first.
	turns []string
}

// slotWaiter is one result waiting for a slot. ready is closed, under the
// pool's lock, when it gets one.
type slotWaiter struct {
	ready chan struct{}
}

func newSlotPool(total, perOrg, maxWaiting int) *slotPool {
	return &slotPool{
		free: total, perOrg: perOrg, maxWaiting: maxWaiting,
		running: map[string]int{}, waiting: map[string][]*slotWaiter{},
	}
}

// setLimits changes the limits per organization. What already runs or waits
// goes on.
func (p *slotPool) setLimits(perOrg, maxWaiting int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.perOrg = perOrg
	p.maxWaiting = maxWaiting
	p.serve()
}

// acquire takes a slot for the organization, waiting for its turn for up to
// wait. It returns ErrBusy when the turn did not come, at once when too many
// results of the organization are waiting already.
func (p *slotPool) acquire(ctx context.Context, orgUID string, wait time.Duration) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	waiter, ok := p.enqueue(orgUID)
	if !ok {
		return nil, ErrBusy
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-waiter.ready:
		return func() { p.release(orgUID) }, nil
	case <-timer.C:
		p.abandon(orgUID, waiter)

		return nil, ErrBusy
	case <-ctx.Done():
		p.abandon(orgUID, waiter)

		return nil, ctx.Err()
	}
}

// enqueue adds a result to its organization's queue and serves it if it can
// start now. It reports false when the queue is full.
func (p *slotPool) enqueue(orgUID string) (*slotWaiter, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	startsNow := p.free > 0 && p.running[orgUID] < p.perOrg
	if !startsNow && len(p.waiting[orgUID]) >= p.maxWaiting {
		return nil, false
	}

	if len(p.waiting[orgUID]) == 0 {
		p.turns = append(p.turns, orgUID)
	}

	waiter := &slotWaiter{ready: make(chan struct{})}
	p.waiting[orgUID] = append(p.waiting[orgUID], waiter)
	p.serve()

	return waiter, true
}

func (p *slotPool) release(orgUID string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.giveBack(orgUID)
}

// abandon forgets a result that stopped waiting, and gives back the slot it may
// have received in the meantime.
func (p *slotPool) abandon(orgUID string, waiter *slotWaiter) {
	p.mu.Lock()
	defer p.mu.Unlock()

	index := slices.Index(p.waiting[orgUID], waiter)
	if index < 0 {
		p.giveBack(orgUID)

		return
	}

	p.setQueue(orgUID, slices.Delete(p.waiting[orgUID], index, index+1))

	if len(p.waiting[orgUID]) == 0 {
		p.turns = slices.DeleteFunc(p.turns, func(uid string) bool { return uid == orgUID })
	}
}

func (p *slotPool) giveBack(orgUID string) {
	p.free++
	p.running[orgUID]--

	if p.running[orgUID] == 0 {
		delete(p.running, orgUID)
	}

	p.serve()
}

// serve gives the free slots to the organizations in turn, skipping those that
// already hold all they may. One that is served goes to the end of the line.
func (p *slotPool) serve() {
	for p.free > 0 {
		index := slices.IndexFunc(p.turns, func(uid string) bool { return p.running[uid] < p.perOrg })
		if index < 0 {
			return
		}

		orgUID := p.turns[index]
		p.turns = slices.Delete(p.turns, index, index+1)

		queue := p.waiting[orgUID]
		p.free--
		p.running[orgUID]++
		close(queue[0].ready)
		p.setQueue(orgUID, slices.Delete(queue, 0, 1))

		if len(p.waiting[orgUID]) > 0 {
			p.turns = append(p.turns, orgUID)
		}
	}
}

func (p *slotPool) setQueue(orgUID string, queue []*slotWaiter) {
	if len(queue) == 0 {
		delete(p.waiting, orgUID)

		return
	}

	p.waiting[orgUID] = queue
}
