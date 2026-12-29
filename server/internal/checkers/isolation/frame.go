// Package isolation runs code that reads what a hostile server sends in a
// child process of the same binary (spec 2026-12-29-02).
//
// A worker recovers a panic only in the goroutine that calls a checker, and
// nothing recovers an out of memory of the Go runtime. A protocol library that
// panics in a goroutine of its own, or allocates the size a server announces,
// would take the worker down with it, and the API when they share a process.
// In a child, it takes down one run.
//
// The first half of the package (frames, memory limits, the command) is shared
// with the js scripts, which run in children of their own (spec 2026-11-02-06).
// The second half runs a checker: see Execute and Serve.
package isolation

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
)

// frameHeaderBytes is the big-endian length in front of every frame.
const frameHeaderBytes = 4

// ErrFrameTooLarge is a frame over its cap.
var ErrFrameTooLarge = errors.New("message too large")

// WriteFrame writes msg as one length-prefixed JSON frame.
func WriteFrame(dst io.Writer, msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("encoding a message: %w", err)
	}

	if uint64(len(body)) > math.MaxUint32-frameHeaderBytes {
		return ErrFrameTooLarge
	}

	frame := make([]byte, 0, frameHeaderBytes+len(body))
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(body)))
	frame = append(frame, body...)

	if _, err := dst.Write(frame); err != nil {
		return fmt.Errorf("writing a message: %w", err)
	}

	return nil
}

// ReadFrameBody reads the body of one frame of at most limit bytes. It
// returns io.EOF as is when the peer left between two frames.
func ReadFrameBody(src *bufio.Reader, limit int) ([]byte, error) {
	var header [frameHeaderBytes]byte
	if _, err := io.ReadFull(src, header[:]); err != nil {
		return nil, err //nolint:wrapcheck // io.EOF is how the caller sees the peer leave.
	}

	size := binary.BigEndian.Uint32(header[:])
	if uint64(size) > uint64(limit) {
		return nil, fmt.Errorf("%w: %d bytes, the limit is %d", ErrFrameTooLarge, size, limit)
	}

	body := make([]byte, size)
	if _, err := io.ReadFull(src, body); err != nil {
		return nil, fmt.Errorf("reading a message: %w", err)
	}

	return body, nil
}
