package isolation

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

const (
	// maxFrameBytes caps a frame, either way: a screenshot is the largest
	// thing that crosses.
	maxFrameBytes = 64 << 20
	// maxReadBytes is how much one read of a connection brings over.
	maxReadBytes = 32 << 10
	// maxWriteBytes is how much one write of a connection carries.
	maxWriteBytes = 256 << 10
)

// message is one frame. Exactly one field is set.
type message struct {
	// Parent to child.
	Run   *runMsg   `json:"run,omitempty"`
	Reply *replyMsg `json:"reply,omitempty"`
	Call  *callMsg  `json:"call,omitempty"`

	// Child to parent.
	Op     *opMsg     `json:"op,omitempty"`
	Done   *doneMsg   `json:"done,omitempty"`
	Return *returnMsg `json:"return,omitempty"`
}

// runMsg starts a run. It is how the check's secrets reach the child: over its
// stdin, never its arguments or its environment.
type runMsg struct {
	ID            uint64          `json:"id"`
	Config        json.RawMessage `json:"config"`
	DeadlineNs    int64           `json:"deadlineNs,omitempty"`
	MemoryLimit   int64           `json:"memoryLimit"`
	Tunneled      bool            `json:"tunneled,omitempty"`
	ForcedCapture bool            `json:"forcedCapture,omitempty"`
}

// opKind is what the child asks of a connection the parent holds.
type opKind string

const (
	opDial     opKind = "dial"
	opRead     opKind = "read"
	opWrite    opKind = "write"
	opClose    opKind = "close"
	opDeadline opKind = "deadline"
)

// opMsg is the child using a connection the parent holds.
type opMsg struct {
	ID   uint64 `json:"id"`
	Run  uint64 `json:"run"`
	Kind opKind `json:"kind"`
	Conn uint64 `json:"conn,omitempty"`
	Data []byte `json:"data,omitempty"`

	Network string `json:"network,omitempty"`
	Addr    string `json:"addr,omitempty"`

	// ForRead and ForWrite say which deadline TimeNs is; a zero TimeNs removes
	// it. For a dial, TimeNs is when to give up.
	ForRead  bool  `json:"forRead,omitempty"`
	ForWrite bool  `json:"forWrite,omitempty"`
	TimeNs   int64 `json:"timeNs,omitempty"`
}

// replyMsg answers an opMsg.
type replyMsg struct {
	ID     uint64     `json:"id"`
	Conn   uint64     `json:"conn,omitempty"`
	N      int        `json:"n,omitempty"`
	Data   []byte     `json:"data,omitempty"`
	Local  *wireAddr  `json:"local,omitempty"`
	Remote *wireAddr  `json:"remote,omitempty"`
	Err    *wireError `json:"err,omitempty"`
}

// callMsg calls a method of the session the child holds.
type callMsg struct {
	ID         uint64          `json:"id"`
	Method     string          `json:"method"`
	Args       json.RawMessage `json:"args,omitempty"`
	DeadlineNs int64           `json:"deadlineNs,omitempty"`
}

// returnMsg answers a callMsg.
type returnMsg struct {
	ID    uint64          `json:"id"`
	Value json.RawMessage `json:"value,omitempty"`
	Err   string          `json:"err,omitempty"`
}

// doneMsg ends a run, or says a session is open.
type doneMsg struct {
	Run    uint64          `json:"run"`
	Result []byte          `json:"result,omitempty"`
	Value  json.RawMessage `json:"value,omitempty"`
	Err    string          `json:"err,omitempty"`
}

//nolint:gochecknoinits // gob needs the types an Output may nest, once.
func init() {
	gob.Register(map[string]any{})
	gob.Register([]any{})
	gob.Register([]string{})
	gob.Register([]map[string]any{})
}

// encodeResult keeps the Go type of every metric and output value, which JSON
// would not: an int stays an int, 2.0 stays a float64.
func encodeResult(result *checkerdef.Result) ([]byte, error) {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(result); err != nil {
		return nil, fmt.Errorf("encoding the result: %w", err)
	}

	return buf.Bytes(), nil
}

func decodeResult(data []byte) (*checkerdef.Result, error) {
	result := &checkerdef.Result{}
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(result); err != nil {
		return nil, fmt.Errorf("decoding the result: %w", err)
	}

	return result, nil
}

// wireAddr is a net.Addr.
type wireAddr struct {
	Network string `json:"network"`
	Text    string `json:"text"`
	IP      net.IP `json:"ip,omitempty"`
	Port    int    `json:"port,omitempty"`
	Zone    string `json:"zone,omitempty"`
}

func encodeAddr(addr net.Addr) *wireAddr {
	if addr == nil {
		return nil
	}

	out := &wireAddr{Network: addr.Network(), Text: addr.String()}
	if tcp, ok := addr.(*net.TCPAddr); ok {
		out.IP, out.Port, out.Zone = tcp.IP, tcp.Port, tcp.Zone
	}

	return out
}

func (a *wireAddr) Addr() net.Addr {
	switch {
	case a == nil:
		return &net.TCPAddr{}
	case a.Network == "tcp":
		// Libraries assert *net.TCPAddr (the FTP one panics otherwise).
		return &net.TCPAddr{IP: a.IP, Port: a.Port, Zone: a.Zone}
	default:
		return &net.UnixAddr{Name: a.Text, Net: a.Network}
	}
}

// wireError is an error of a connection. Its message crosses as is, with what
// protocol libraries test for: the sentinel, the errno, whether it is a
// timeout.
type wireError struct {
	Message  string `json:"message"`
	Sentinel string `json:"sentinel,omitempty"`
	Errno    uint64 `json:"errno,omitempty"`
	Timeout  bool   `json:"timeout,omitempty"`
}

// sentinel is an error a library compares with, and its name on the wire.
type sentinel struct {
	name string
	err  error
}

//nolint:gochecknoglobals // Fixed list, in the order they are tried.
var sentinels = []*sentinel{
	{"eof", io.EOF},
	{"unexpected-eof", io.ErrUnexpectedEOF},
	{"closed", net.ErrClosed},
	{"io-deadline", os.ErrDeadlineExceeded},
	{"deadline", context.DeadlineExceeded},
	{"canceled", context.Canceled},
	{"socket-not-allowed", checkerdef.ErrLocalSocketNotAllowed},
	{"socket-tunneled", checkerdef.ErrLocalSocketTunneled},
}

func encodeError(err error) *wireError {
	if err == nil {
		return nil
	}

	out := &wireError{Message: err.Error()}

	for _, known := range sentinels {
		if errors.Is(err, known.err) {
			out.Sentinel = known.name

			break
		}
	}

	var errno syscall.Errno
	if errors.As(err, &errno) {
		out.Errno = uint64(errno)
	}

	var netErr net.Error
	out.Timeout = errors.As(err, &netErr) && netErr.Timeout()

	return out
}

// Err rebuilds the error in the child.
func (e *wireError) Err() error {
	if e == nil {
		return nil
	}

	out := &connError{message: e.Message, timeout: e.Timeout}

	for _, known := range sentinels {
		if known.name != e.Sentinel {
			continue
		}

		// Compared with ==, io.EOF must be itself.
		if known.err.Error() == e.Message {
			return known.err
		}

		out.causes = append(out.causes, known.err)
	}

	if e.Errno != 0 {
		out.causes = append(out.causes, syscall.Errno(e.Errno))
	}

	return out
}

// connError is an error of a connection the parent holds, seen by the child.
type connError struct {
	message string
	timeout bool
	causes  []error
}

func (e *connError) Error() string { return e.message }

// Timeout implements net.Error.
func (e *connError) Timeout() bool { return e.timeout }

// Temporary implements net.Error.
func (e *connError) Temporary() bool { return e.timeout }

func (e *connError) Unwrap() []error { return e.causes }

// timeToWire turns a deadline into its wire form, 0 for none.
func timeToWire(deadline time.Time) int64 {
	if deadline.IsZero() {
		return 0
	}

	// Libraries interrupt an operation with a deadline far in the past.
	return max(deadline.UnixNano(), 1)
}

func timeFromWire(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}

	return time.Unix(0, ns)
}
