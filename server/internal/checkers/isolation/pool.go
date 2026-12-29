package isolation

import (
	"sync"
	"time"
)

const (
	// maxIdle is how many children of one kind wait for the next run.
	maxIdle = 4
	// idleTTL is how long a child waits for the next run: longer than the
	// usual period of a check, so a steady load starts no process.
	idleTTL = 2 * time.Minute
	// maxRuns is how many runs a child serves before it is replaced.
	maxRuns = 500
)

// Starting a child costs about 45 ms of CPU, 50 times the check itself for a
// Redis PING, so a child that reported serves the next run. It still serves
// one run at a time: a hostile server takes down its own run, not its
// neighbours'. What it could leave behind is a goroutine that takes down the
// next run instead, which is then run again in a new child (see execute).
type pool struct {
	mu   sync.Mutex
	idle map[string][]*idleProcess
}

type idleProcess struct {
	*process

	expiry *time.Timer
}

//nolint:gochecknoglobals // The children of this process.
var children = &pool{idle: map[string][]*idleProcess{}}

// take returns an idle child of kind, or nil.
func (p *pool) take(kind string) *process {
	p.mu.Lock()
	defer p.mu.Unlock()

	for list := p.idle[kind]; len(list) > 0; list = p.idle[kind] {
		last := list[len(list)-1]
		p.idle[kind] = list[:len(list)-1]
		last.expiry.Stop()

		if last.alive() {
			return last.process
		}
	}

	return nil
}

// give keeps a child for the next run, or ends it.
func (p *pool) give(proc *process) {
	p.mu.Lock()

	if proc.runs >= maxRuns || len(p.idle[proc.kind]) >= maxIdle || proc.memoryLimit != MemoryLimit() {
		p.mu.Unlock()
		proc.stop()

		return
	}

	p.idle[proc.kind] = append(p.idle[proc.kind], &idleProcess{
		process: proc,
		expiry:  time.AfterFunc(idleTTL, func() { p.expire(proc) }),
	})
	p.mu.Unlock()
}

// expire ends a child that waited too long. One taken meanwhile is left alone.
func (p *pool) expire(proc *process) {
	if p.remove(proc) {
		proc.stop()
	}
}

func (p *pool) remove(proc *process) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	list := p.idle[proc.kind]
	for i, candidate := range list {
		if candidate.process == proc {
			p.idle[proc.kind] = append(list[:i:i], list[i+1:]...)

			return true
		}
	}

	return false
}

// StopIdle ends every idle child and waits for them.
func StopIdle() {
	children.mu.Lock()
	idle := children.idle
	children.idle = map[string][]*idleProcess{}
	children.mu.Unlock()

	for _, list := range idle {
		for _, proc := range list {
			proc.expiry.Stop()
			proc.stop()
		}
	}
}
