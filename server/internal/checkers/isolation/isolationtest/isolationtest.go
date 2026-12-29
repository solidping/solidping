// Package isolationtest helps the tests of a checker that runs in a child
// process: the test binary is that child too.
package isolationtest

import (
	"os"
	"testing"

	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

// Setup makes the children count in the coverage. Go registers its coverage
// exit hooks in the main package's init, which runs after the checker's: a
// child that exits from that init writes no counters. When go test collects
// coverage (it sets GOCOVERDIR), the children get it too and run from Main.
// Without coverage they run from init, as in production.
//
// Call it from a package variable, which is set before the package's init.
func Setup() bool {
	if dir := os.Getenv("GOCOVERDIR"); dir != "" {
		isolation.DeferChildren("GOCOVERDIR=" + dir)
	}

	return true
}

// Main is the TestMain of the package.
func Main(m *testing.M) {
	if code, child := isolation.ServeDeferred(); child {
		os.Exit(code)
	}

	code := m.Run()

	// Before go test merges the coverage: a child writes its own as it exits.
	isolation.StopIdle()
	os.Exit(code)
}
