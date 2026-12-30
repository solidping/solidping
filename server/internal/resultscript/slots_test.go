package resultscript

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

const (
	endless = `while (true) {}`
	// soon is well under slotWait, with room for a slow machine.
	soon = 5 * time.Second
)

// flood keeps scripts of the organization that never end running and waiting,
// far more than the process has slots, until the returned function is called.
func flood(t *testing.T, orgUID string) func() {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	refused := make(chan struct{}, 1)

	var group sync.WaitGroup

	for range 2*maxWaitingPerOrg + 5 {
		group.Go(func() {
			for ctx.Err() == nil {
				if errors.Is(Apply(ctx, orgUID, endless, upResult(), Received{}), ErrBusy) {
					select {
					case refused <- struct{}{}:
					default:
					}

					time.Sleep(20 * time.Millisecond)
				}
			}
		})
	}

	// A refused result means that the queue is full.
	select {
	case <-refused:
	case <-time.After(time.Second):
	}

	return func() {
		cancel()
		group.Wait()
	}
}

//nolint:paralleltest // floods the slots of the process
func TestApplyWhileAnotherOrganizationFloods(t *testing.T) {
	r := require.New(t)
	defer flood(t, "flooder")()

	for range 5 {
		result := upResult()
		started := time.Now()

		r.NoError(Apply(t.Context(), "victim", `return {status: "warning"};`, result, Received{}))
		r.Equal(checkerdef.StatusWarning, result.Status)
		r.Equal(msgWarning, result.Output[checkerdef.OutputKeyError])
		r.Less(time.Since(started), soon)
	}
}

// Two organizations hold every slot and have a queue: the others still get
// their turn.
//
//nolint:paralleltest // floods the slots of the process
func TestApplyServesOrganizationsInTurn(t *testing.T) {
	defer flood(t, "flooder-1")()
	defer flood(t, "flooder-2")()

	var group sync.WaitGroup
	defer group.Wait()

	for _, orgUID := range []string{"small-1", "small-2", "small-3"} {
		group.Go(func() {
			result := upResult()
			started := time.Now()

			ApplyOrFail(t.Context(), orgUID, `return false;`, result, Received{})

			if result.Output[checkerdef.OutputKeyError] != msgFailed || time.Since(started) >= soon {
				t.Errorf("%s: after %s, output %v", orgUID, time.Since(started), result.Output)
			}
		})
	}
}

// Over the waiting limit, a result is refused at once and left as it was.
//
//nolint:paralleltest // floods the slots of the process
func TestApplyOverTheWaitingLimit(t *testing.T) {
	r := require.New(t)

	const orgUID = "crowded"

	// Taken here rather than by scripts, so that no slot comes back meanwhile.
	for range maxPerOrg {
		release, err := slots.acquire(t.Context(), orgUID, slotWait)
		r.NoError(err)

		defer release()
	}

	for range maxWaitingPerOrg {
		waiter, ok := slots.enqueue(orgUID)
		r.True(ok)

		defer slots.abandon(orgUID, waiter)
	}

	result := upResult()
	started := time.Now()

	r.ErrorIs(Apply(t.Context(), orgUID, `return false;`, result, Received{}), ErrBusy)
	r.Less(time.Since(started), time.Second)
	r.Equal(upResult(), result)

	// A caller that has to record something gets an error, never an unjudged up.
	ApplyOrFail(t.Context(), orgUID, `return true;`, result, Received{})
	r.Equal(checkerdef.StatusError, result.Status)
	r.Contains(result.Output[checkerdef.OutputKeyError], "did not run")

	r.NoError(Apply(t.Context(), "quiet", `return true;`, upResult(), Received{}), "another one is not refused")
}

// With one organization every script runs, two at most at once, and a script
// that times out or throws gives its slot back.
//
//nolint:paralleltest // watches the slots of the process
func TestApplySingleOrganization(t *testing.T) {
	const orgUID = "single"

	r := require.New(t)
	scripts := []string{endless, `throw new Error("no");`, `return true;`, `return false;`}
	wants := []checkerdef.Status{
		checkerdef.StatusError, checkerdef.StatusError, checkerdef.StatusUp, checkerdef.StatusDown,
	}

	var (
		done    = make(chan struct{})
		most    atomic.Int64
		watcher sync.WaitGroup
		group   sync.WaitGroup
	)

	watcher.Go(func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
				slots.mu.Lock()
				most.Store(max(most.Load(), int64(slots.running[orgUID])))
				slots.mu.Unlock()
			}
		}
	})

	results := make([]*checkerdef.Result, 3*len(scripts))
	errs := make([]error, len(results))

	for i := range results {
		results[i] = upResult()

		group.Go(func() {
			errs[i] = Apply(t.Context(), orgUID, scripts[i%len(scripts)], results[i], Received{})
		})
	}

	group.Wait()
	close(done)
	watcher.Wait()

	for i, result := range results {
		r.NoError(errs[i])
		r.Equal(wants[i%len(wants)], result.Status, "script %d, output: %v", i, result.Output)
	}

	r.EqualValues(maxPerOrg, most.Load())
	r.Zero(slots.running[orgUID])
	r.Equal(maxConcurrent, slots.free)
}

func isReady(waiter *slotWaiter) bool {
	select {
	case <-waiter.ready:
		return true
	default:
		return false
	}
}

// Turns go from one organization to the next, whatever the order of arrival.
func TestSlotPoolTurns(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	pool := newSlotPool(1, 1, 10)

	type entry struct {
		orgUID string
		waiter *slotWaiter
	}

	var pending []entry

	for _, orgUID := range []string{"a", "a", "a", "a", "b", "b", "c"} {
		waiter, ok := pool.enqueue(orgUID)
		r.True(ok)

		pending = append(pending, entry{orgUID, waiter})
	}

	var served []string

	for len(pending) > 0 {
		for i, candidate := range pending {
			if isReady(candidate.waiter) {
				served = append(served, candidate.orgUID)
				pending = append(pending[:i:i], pending[i+1:]...)

				pool.release(candidate.orgUID)

				break
			}
		}
	}

	r.Equal([]string{"a", "a", "b", "c", "a", "b", "a"}, served)
	requireIdle(t, pool, 1)
}

func requireIdle(t *testing.T, pool *slotPool, total int) {
	t.Helper()

	r := require.New(t)
	r.Equal(total, pool.free)
	r.Empty(pool.running)
	r.Empty(pool.waiting)
	r.Empty(pool.turns)
}

// A result that stops waiting leaves nothing behind, even when its slot came at
// the same moment.
func TestSlotPoolAbandon(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	pool := newSlotPool(1, 1, 10)

	release, err := pool.acquire(t.Context(), "a", time.Second)
	r.NoError(err)

	_, err = pool.acquire(t.Context(), "b", time.Millisecond)
	r.ErrorIs(err, ErrBusy, "the turn did not come")

	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()

	_, err = pool.acquire(ctx, "b", time.Minute)
	r.ErrorIs(err, context.DeadlineExceeded)

	_, err = pool.acquire(ctx, "b", time.Minute)
	r.ErrorIs(err, context.DeadlineExceeded, "not even queued")

	late, ok := pool.enqueue("b")
	r.True(ok)

	release()
	r.True(isReady(late))

	next, ok := pool.enqueue("c")
	r.True(ok)
	r.False(isReady(next))

	pool.abandon("b", late)
	r.True(isReady(next), "the slot goes to the next one")

	pool.release("c")
	requireIdle(t, pool, 1)
}

// A process that serves one organization gives it every slot, and refuses none
// of its results.
func TestSlotPoolSetLimits(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	pool := newSlotPool(4, 2, 1)

	waiters := make([]*slotWaiter, 0, 10)

	for range 3 {
		waiter, ok := pool.enqueue("a")
		r.True(ok)

		waiters = append(waiters, waiter)
	}

	_, ok := pool.enqueue("a")
	r.False(ok)
	r.False(isReady(waiters[2]))

	pool.setLimits(4, math.MaxInt)
	r.True(isReady(waiters[2]), "one that waits starts")

	for range 7 {
		waiter, queued := pool.enqueue("a")
		r.True(queued)

		waiters = append(waiters, waiter)
	}

	r.True(isReady(waiters[3]))
	r.False(isReady(waiters[4]))

	// Back to the shared limits: the four that run go on, and no other starts
	// before the organization is under its two again.
	pool.setLimits(2, 1)

	_, ok = pool.enqueue("a")
	r.False(ok)

	pool.release("a")
	pool.release("a")
	r.False(isReady(waiters[4]))

	pool.release("a")
	r.True(isReady(waiters[4]))
	r.False(isReady(waiters[5]))
}

//nolint:paralleltest // reads the limit of the process
func TestPerOrganization(t *testing.T) {
	r := require.New(t)
	r.Equal(maxPerOrg, PerOrganization())

	t.Cleanup(func() { SetOneOrganization(false) })

	SetOneOrganization(true)
	r.Equal(maxConcurrent, PerOrganization())

	SetOneOrganization(false)
	r.Equal(maxPerOrg, PerOrganization())
}
