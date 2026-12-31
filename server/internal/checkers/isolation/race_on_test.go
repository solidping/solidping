//go:build race

package isolation_test

// memoryDeath matches the error of a check that hit its memory limit. Under the
// race detector, ThreadSanitizer can be the first to be refused memory, and it
// ends the process with its own message.
const memoryDeath = "(memory limit|ThreadSanitizer failed to allocate)"
