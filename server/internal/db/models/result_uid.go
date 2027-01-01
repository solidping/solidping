package models

import (
	"bytes"
	"sync"

	"github.com/google/uuid"
)

// resultUIDTail holds the random bytes every result UID of this process ends
// with, drawn once. Only its last 8 bytes reach a UID: the timestamp replaces
// the first ones.
//
//nolint:gochecknoglobals // one draw per process is the point
var resultUIDTail = sync.OnceValue(uuid.New)

// NewResultUID returns the UID of a new row of the results table: a UUIDv7
// whose random part is drawn once per process instead of once per UID.
//
// Random bits do not compress, and the UID was the largest column of the
// result archives (internal/archive). With a shared ending only the timestamp
// differs from one row to the next.
//
// It stays unique: within a process the uuid package makes the timestamp part
// strictly increasing, even when the clock steps back, and two processes
// differ by 62 random bits. It can be guessed by whoever has seen another UID
// of the same process, so a result UID must never grant access on its own, and
// nothing but results may use this function.
func NewResultUID() string {
	tail := resultUIDTail()

	return uuid.Must(uuid.NewV7FromReader(bytes.NewReader(tail[:]))).String()
}
