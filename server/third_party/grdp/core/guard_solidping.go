// guard_solidping.go is part of the SolidPing hardening of this vendored fork
// (see README-solidping.md): the target of a check is not trusted, so nothing
// it sends may end the process.
package core

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
)

// Recover is deferred at the top of every goroutine that handles what the
// server sent: it turns a panic into an error given to onPanic. A panic of
// onPanic itself, which runs what the caller registered, is only logged.
func Recover(where string, onPanic func(error)) {
	cause := recover()
	if cause == nil {
		return
	}

	slog.Error("grdp: panic", "where", where, "cause", cause, "stack", string(debug.Stack()))

	if onPanic != nil {
		defer Recover(where+": error listener", nil)
		onPanic(fmt.Errorf("invalid data from the server: %s: %v", where, cause))
	}
}

// Go runs fn in a goroutine under Recover.
func Go(where string, onPanic func(error), fn func()) {
	go func() {
		defer Recover(where, onPanic)
		fn()
	}()
}

// AfterFunc is time.AfterFunc with fn, which gets a goroutine of its own,
// under Recover.
func AfterFunc(delay time.Duration, where string, onPanic func(error), fn func()) *time.Timer {
	return time.AfterFunc(delay, func() {
		defer Recover(where, onPanic)
		fn()
	})
}
