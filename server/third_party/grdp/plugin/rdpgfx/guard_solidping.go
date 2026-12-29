// guard_solidping.go is part of the SolidPing hardening of this vendored fork
// (see README-solidping.md).
package rdpgfx

import (
	"sync"

	"github.com/fclairamb/solidping/server/third_party/grdp/core"
)

// maxSurfacePixels bounds a surface the server asks for: the widest and the
// tallest it can announce would take 16 GB.
const maxSurfacePixels = 16 << 20

// workGroup is a sync.WaitGroup whose Wait panics with what a worker panicked
// with: the decode loop recovers it, which it cannot do in another goroutine.
type workGroup struct {
	wg     sync.WaitGroup
	mu     sync.Mutex
	failed any
}

func (w *workGroup) Go(fn func()) {
	w.wg.Go(func() {
		defer func() {
			if cause := recover(); cause != nil {
				w.mu.Lock()
				w.failed = cause
				w.mu.Unlock()
			}
		}()
		fn()
	})
}

func (w *workGroup) Wait() {
	w.wg.Wait()

	if w.failed != nil {
		panic(w.failed)
	}
}

// SetPanicCallback registers what is told of a panic in a goroutine of the
// handler that does not run again by itself.
func (g *GfxHandler) SetPanicCallback(fn func(error)) { g.onPanic = fn }

// notify runs a callback in its goroutine.
func (g *GfxHandler) notify(fn func()) { core.Go("graphics callback", g.onPanic, fn) }
