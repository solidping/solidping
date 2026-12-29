package isolationtest

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	envSubprocess     = "ISOLATIONTEST_CRASH_CASE"
	subprocessTimeout = 2 * time.Minute
)

// InSubprocess runs the calling test again in a process of its own and reports
// true there. The crash cases go through it: were the check to run in the
// caller's process again, the hostile reply would end the subprocess, so one
// test fails and not the whole package.
//
//	if !isolationtest.InSubprocess(t) {
//		return
//	}
func InSubprocess(t *testing.T) bool {
	t.Helper()

	if os.Getenv(envSubprocess) == t.Name() {
		return true
	}

	ctx, cancel := context.WithTimeout(t.Context(), subprocessTimeout)
	defer cancel()

	// Each level of a subtest name is matched on its own.
	levels := strings.Split(t.Name(), "/")
	for i, level := range levels {
		levels[i] = "^" + regexp.QuoteMeta(level) + "$"
	}

	args := []string{"-test.run=" + strings.Join(levels, "/"), "-test.v", "-test.count=1"}
	if dir := os.Getenv("GOCOVERDIR"); dir != "" {
		args = append(args, "-test.gocoverdir="+dir) // What it covers counts too.
	}

	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Env = append(os.Environ(), envSubprocess+"="+t.Name())

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("the process did not survive, or the test failed in it: %v\n%s", err, out)
	}

	return false
}
