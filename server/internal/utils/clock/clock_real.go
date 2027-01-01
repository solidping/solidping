package clock

import "time"

// Real is the production Clock implementation that delegates to the standard library.
type Real struct{}

// Now returns the current wall-clock time.
func (Real) Now() time.Time { return time.Now() }
