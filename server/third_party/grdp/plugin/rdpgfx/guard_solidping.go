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

const (
	// maxPayloadBytes bounds what the segments of one payload decompress to.
	maxPayloadBytes = maxSurfacePixels * 4
	// maxSegmentBytes bounds what one compressed segment decompresses to, as
	// FreeRDP does: a match of a few bits can announce any length.
	maxSegmentBytes = 64 << 10
	// maxBandHeight is the tallest ClearCodec band, as in FreeRDP.
	maxBandHeight = 52
)

// tooLarge reports an area the server names that no surface can have.
func tooLarge(w, h int) bool { return w*h > maxSurfacePixels }

// queueUpdate adds an update to those of the packet being decoded. A packet
// can name the same area 65,535 times in 4 bytes each: past the size of the
// largest surface, what is queued leaves first.
func (g *GfxHandler) queueUpdate(update BitmapUpdate) {
	if len(g.updatesBuf) > 0 && g.updatesBytes+len(update.Data) > maxPayloadBytes {
		g.flushUpdates()
	}

	g.updatesBuf = append(g.updatesBuf, update)
	g.updatesBytes += len(update.Data)
}

// flushUpdates emits the queued updates.
func (g *GfxHandler) flushUpdates() {
	if len(g.updatesBuf) > 0 {
		g.emitAndReleaseUpdates(g.updatesBuf)
	}

	g.updatesBuf = g.updatesBuf[:0]
	g.updatesBytes = 0
}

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
// handler. None of them runs again after one: the callback is to end the
// session. Set it before the first packet.
func (g *GfxHandler) SetPanicCallback(fn func(error)) { g.onPanic = fn }

// fail reports a panic in a goroutine of the handler. The callback is read
// then, since the goroutines start before it is registered.
func (g *GfxHandler) fail(err error) {
	if g.onPanic != nil {
		g.onPanic(err)
	}
}

// notify runs a callback in its goroutine.
func (g *GfxHandler) notify(fn func()) { core.Go("graphics callback", g.fail, fn) }
