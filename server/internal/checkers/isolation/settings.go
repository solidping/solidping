package isolation

import (
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	// EnvChild marks the process as the child of a kind of check. It is the
	// hidden subcommand: any binary linking the checker's package becomes a
	// child when it is set (see Serve).
	EnvChild = "SP_CHECK_CHILD"
	// DefaultMemoryLimit is a check process's heap limit.
	DefaultMemoryLimit = 128 << 20
	// minMemoryLimit is the smallest limit SP_CHECK_MEMORY_LIMIT_MB may set.
	minMemoryLimit = 32 << 20
)

// Settings decides what a check process may use. There is no setting to run
// these checks in the worker process: that is the hole this package closes.
type Settings struct {
	// MemoryLimit is the child's heap limit, in bytes
	// (SP_CHECK_MEMORY_LIMIT_MB).
	MemoryLimit int64
	// CgroupDir is a delegated cgroup v2 directory each child gets its own
	// sub-cgroup of, shared with the js scripts (SP_JS_CGROUP). Linux only;
	// empty means none.
	CgroupDir string
	// Executable is the binary started as the child; empty means this one.
	Executable string
}

//nolint:gochecknoglobals // Process-wide setting, read on every start.
var currentSettings atomic.Pointer[Settings]

//nolint:gochecknoinits // Reads the operator's environment once.
func init() {
	settings := settingsFromEnv(os.Getenv)
	currentSettings.Store(&settings)
}

func settingsFromEnv(getenv func(string) string) Settings {
	settings := Settings{
		MemoryLimit: DefaultMemoryLimit,
		CgroupDir:   strings.TrimSpace(getenv("SP_JS_CGROUP")),
	}

	mib, err := strconv.ParseInt(strings.TrimSpace(getenv("SP_CHECK_MEMORY_LIMIT_MB")), 10, 32)
	if err == nil && mib*BytesPerMiB >= minMemoryLimit {
		settings.MemoryLimit = mib * BytesPerMiB
	}

	return settings
}

// SetSettings replaces the settings and returns the previous ones. Children
// already running keep theirs.
func SetSettings(settings Settings) Settings {
	if settings.MemoryLimit <= 0 {
		settings.MemoryLimit = DefaultMemoryLimit
	}

	return *currentSettings.Swap(&settings)
}

// MemoryLimit is the heap limit check processes start with.
func MemoryLimit() int64 {
	return currentSettings.Load().MemoryLimit
}

// inheritedEnv is what a child keeps of this process's environment: where the
// TLS roots are, the Go knobs and the time zone, so a check behaves as it did
// in this process. Nothing else (database URL, keys) reaches it.
//
//nolint:gochecknoglobals // Fixed list.
var inheritedEnv = []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "GODEBUG", "TZ"}

func childEnv(kind string) []string {
	env := []string{EnvChild + "=" + kind}

	for _, name := range inheritedEnv {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}

	return append(env, childExtraEnv...)
}
