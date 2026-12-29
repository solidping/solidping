package isolation

import "time"

// SettingsFromEnv is settingsFromEnv.
func SettingsFromEnv(getenv func(string) string) Settings { return settingsFromEnv(getenv) }

const (
	MaxIdle        = maxIdle
	MinMemoryLimit = minMemoryLimit
)

// ErrorOverTheWire is err as the child sees it.
func ErrorOverTheWire(err error) error { return encodeError(err).Err() }

// WireTime is at once it crossed to the other side.
func WireTime(at time.Time) time.Time { return timeFromWire(timeToWire(at)) }

// IdleCount is how many children of kind wait.
func IdleCount(kind string) int {
	children.mu.Lock()
	defer children.mu.Unlock()

	return len(children.idle[kind])
}

// ExpireIdle runs the expiry of every idle child of kind now.
func ExpireIdle(kind string) {
	children.mu.Lock()
	list := append([]*idleProcess(nil), children.idle[kind]...)
	children.mu.Unlock()

	for _, proc := range list {
		children.expire(proc.process)
		children.expire(proc.process) // Already gone: does nothing.
	}
}

// KillIdle kills every idle child of kind and leaves it in the pool.
func KillIdle(kind string) {
	children.mu.Lock()
	defer children.mu.Unlock()

	for _, proc := range children.idle[kind] {
		proc.kill()
		<-proc.exited
	}
}

// AgeIdle makes the idle children of kind serve their last run next.
func AgeIdle(kind string) {
	children.mu.Lock()
	defer children.mu.Unlock()

	for _, proc := range children.idle[kind] {
		proc.runs = maxRuns
	}
}
