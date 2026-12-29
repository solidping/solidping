//go:build !linux

package isolation

import (
	"fmt"
	"os"
	"os/exec"
)

// Executable is the path a child is started from: this binary.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("the running binary is unknown: %w", err)
	}

	return exe, nil
}

// setChildRlimit has no hard limit to set here: the platform does not
// enforce RLIMIT_AS. The child's watchdog is the limit.
func setChildRlimit(_ int64) error {
	return nil
}

// ConfigureCmd has nothing to configure here.
func ConfigureCmd(_ *exec.Cmd, _, _ string, _ int64) (func(), error) {
	return func() {}, nil
}
