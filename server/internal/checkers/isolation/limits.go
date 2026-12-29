package isolation

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// ExitMemory is a child's exit code when its memory watchdog fired.
	ExitMemory = 3
	// BytesPerMiB converts a limit given in MiB.
	BytesPerMiB = 1 << 20
	// StderrCap bounds what is kept of a child's stderr.
	StderrCap = 16 << 10

	// watchInterval is how often the child's watchdog reads its heap.
	watchInterval = 2 * time.Millisecond
	// gcPercent is the share of the limit the Go GC aims under.
	gcPercent = 80
	// childMaxProcs keeps a child to a couple of threads.
	childMaxProcs = 2
	// percent converts gcPercent.
	percent = 100
	// heapMetric is the live and not yet collected heap.
	heapMetric = "/memory/classes/heap/objects:bytes"
)

// LimitMemory caps this process, a child: a hard limit where the platform has
// one (rlimit on Linux), the Go GC aiming under the limit, and a watchdog that
// exits with ExitMemory once the heap passes it.
func LimitMemory(limit int64) {
	runtime.GOMAXPROCS(childMaxProcs)
	debug.SetMemoryLimit(limit * gcPercent / percent)

	if err := setChildRlimit(limit); err != nil {
		fmt.Fprintln(os.Stderr, "solidping child: rlimit:", err)
	}

	go watchMemory(limit)
}

// watchMemory exits the process once its heap passes limit. Nothing can
// interrupt a library that allocates, so this is what stops it.
func watchMemory(limit int64) {
	samples := []metrics.Sample{{Name: heapMetric}}

	for {
		metrics.Read(samples)

		if heapOver(samples, limit) && stillOverAfterGC(samples, limit) {
			reportOverLimit(limit)
			os.Exit(ExitMemory)
		}

		time.Sleep(watchInterval)
	}
}

func heapOver(samples []metrics.Sample, limit int64) bool {
	heap := samples[0].Value

	return heap.Kind() == metrics.KindUint64 && heap.Uint64() > uint64(limit)
}

func reportOverLimit(limit int64) {
	fmt.Fprintf(os.Stderr, "solidping child: out of memory: heap over the %d MiB limit\n", limit/BytesPerMiB)
}

// PeakedOverLimit reports, once the work is done, whether it went over the
// limit in a way the watchdog can miss: a single native call (flattening a
// 256 MiB rope) allocates past the limit and frees it again within a few
// milliseconds, so a sample taken every watchInterval may never see it. The
// collector has not run yet, so the heap still shows the peak. The soft limit
// keeps the heap well under the hard one otherwise, so only an allocation that
// jumped over it shows here.
func PeakedOverLimit(limit int64) bool {
	samples := []metrics.Sample{{Name: heapMetric}}
	metrics.Read(samples)

	if !heapOver(samples, limit) {
		return false
	}

	reportOverLimit(limit)

	return true
}

// stillOverAfterGC reports whether the heap is over limit once the garbage is
// collected. The heap-objects metric counts the garbage the GC has not freed
// yet, which a native call producing many short-lived strings (a replace with a
// $' template, a few MiB per match) piles up faster than a GC on two threads
// frees it: killing on that figure refused a script the memory budget was
// about to refuse itself, with the budget's clear error.
func stillOverAfterGC(samples []metrics.Sample, limit int64) bool {
	runtime.GC()
	metrics.Read(samples)

	return heapOver(samples, limit)
}

// CappedBuffer keeps the first Cap bytes written to it.
type CappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	Cap int
}

func (b *CappedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if room := b.Cap - b.buf.Len(); room > 0 {
		b.buf.Write(data[:min(room, len(data))])
	}

	return len(data), nil
}

// String returns what was kept.
func (b *CappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// Reset forgets what was kept.
func (b *CappedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.buf.Reset()
}

// DiedOutOfMemory reports whether a child that its parent did not kill died of
// its memory limit: its watchdog fired, the Go runtime could not map more
// memory under the rlimit, or the kernel (a cgroup) killed it.
func DiedOutOfMemory(stderr string, waitErr error) bool {
	if strings.Contains(stderr, "out of memory") {
		return true
	}

	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		return false
	}

	if exitErr.ExitCode() == ExitMemory {
		return true
	}

	// SIGKILL the parent did not send: the OOM killer.
	status, ok := exitErr.Sys().(syscall.WaitStatus)

	return ok && status.Signaled() && status.Signal() == syscall.SIGKILL
}

// DeathLine is the line of a child's stderr saying what happened: a Go panic
// or fatal error when there is one, the last line otherwise.
func DeathLine(text string) string {
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "panic:") || strings.HasPrefix(line, "fatal error:") {
			return line
		}
	}

	lines := strings.Split(strings.TrimSpace(text), "\n")

	return strings.TrimSpace(lines[len(lines)-1])
}
