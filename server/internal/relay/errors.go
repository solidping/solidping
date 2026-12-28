package relay

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
)

// ErrOffline is the failure of a relay that is not connected, or whose
// connection broke. It says nothing about the target.
var ErrOffline = errors.New("the relay is not connected")

// Error is a failure the relay reported.
type Error struct {
	Reason Reason
	// Text is the relay's own detail, possibly empty.
	Text string
}

func (e *Error) Error() string {
	if e.Text == "" {
		return e.Reason.String()
	}

	return e.Reason.String() + " (" + e.Text + ")"
}

// Is makes a lost relay match ErrOffline, whoever reported it.
func (e *Error) Is(target error) bool {
	return target == ErrOffline && e.Reason == ReasonOffline
}

// Timeout makes the time limit of a stream a timeout for the checkers.
func (e *Error) Timeout() bool {
	return e.Reason == ReasonTimeout || e.Reason == ReasonExpired
}

// Temporary completes net.Error.
func (e *Error) Temporary() bool { return false }

// AboutTarget reports whether a reason describes the target, as opposed to the
// relay: the target is down, exactly what the check is for.
func (r Reason) AboutTarget() bool {
	switch r { //nolint:exhaustive // every other reason is the relay's own
	case ReasonRefused, ReasonUnreachable, ReasonTimeout, ReasonNameNotFound, ReasonClosedByTarget:
		return true
	default:
		return false
	}
}

// DialError turns a failure to open addr (`host:port`) into the error a direct
// connection would have given.
func DialError(addr string, failure *Error) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}

	return targetError("dial", address(addr), host, failure)
}

// targetError turns a failure into the error a direct connection would have
// given, so that a checker reports a relayed target the same way.
func targetError(operation string, addr net.Addr, host string, failure *Error) error {
	var cause error

	switch failure.Reason { //nolint:exhaustive // the others have no equivalent
	case ReasonRefused:
		cause = os.NewSyscallError("connect", syscall.ECONNREFUSED)
	case ReasonUnreachable:
		cause = os.NewSyscallError("connect", syscall.EHOSTUNREACH)
	case ReasonClosedByTarget:
		cause = os.NewSyscallError(operation, syscall.ECONNRESET)
	case ReasonTimeout, ReasonExpired:
		cause = os.ErrDeadlineExceeded
	case ReasonNameNotFound:
		cause = &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	case ReasonOffline:
		return ErrOffline
	default:
		return failure
	}

	return &net.OpError{Op: operation, Net: networkTCP, Addr: addr, Err: cause}
}

// reasonOf is the reason to report for an error met on the relay's side.
func reasonOf(err error) Reason {
	var (
		failure *Error
		dnsErr  *net.DNSError
		netErr  net.Error
	)

	switch {
	case errors.As(err, &failure):
		return failure.Reason
	case errors.Is(err, ErrOffline):
		return ReasonOffline
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		return ReasonNameNotFound
	case errors.Is(err, syscall.ECONNREFUSED):
		return ReasonRefused
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return ReasonUnreachable
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return ReasonClosedByTarget
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ReasonTimeout
	default:
		return ReasonInternal
	}
}
