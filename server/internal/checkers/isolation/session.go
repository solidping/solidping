package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// Session is a long-lived session a child holds: the OpenFunc its package gave
// to ServeSession. Its child is its own, never one that served something else.
type Session struct {
	proc   *process
	active *run
	once   sync.Once
}

// OpenSession starts a child and opens the session cfg describes in it. The
// child dials through dialer, in this process. value is decoded into out, also
// when the session did not open: the caller tells from it. extraMemory adds to
// the usual memory limit what the session is known to need.
//
// ctx bounds the opening, and the session's own calls in the child. The caller
// must Close the session: that is what ends the child, so a session whose time
// is over can still be ended properly on the server.
func OpenSession(
	ctx context.Context, kind string, cfg any, dialer checkerdef.ContextDialer, extraMemory int64, out any,
) (*Session, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encoding the session's config: %w", err)
	}

	// The dials of a child run under its current run's context, not this one.
	proc, err := startProcess(kind, MemoryLimit()+extraMemory) //nolint:contextcheck // Same.
	if err != nil {
		return nil, fmt.Errorf("could not start the check process: %w", err)
	}

	active, err := proc.begin(ctx, &request{
		config:   raw,
		dialer:   dialer,
		tunneled: checkerdef.TunnelDialerFrom(ctx) != nil,
	})
	if err != nil {
		return nil, err
	}

	session := &Session{proc: proc, active: active}

	done, err := proc.wait(ctx, active, 0)
	if err == nil && done.Err != "" {
		err = fmt.Errorf("%w: %s", errRunFailed, done.Err)
	}

	if err == nil {
		if err = json.Unmarshal(done.Value, out); err != nil {
			err = fmt.Errorf("decoding the session's reply: %w", err)
		}
	}

	if err != nil {
		session.Close()

		return nil, err
	}

	return session, nil
}

// Call runs a method of the session and decodes what it returned into out. A
// *DiedError means the session is gone.
func (s *Session) Call(ctx context.Context, method string, args, out any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("encoding the arguments of %s: %w", method, err)
	}

	deadline, _ := ctx.Deadline()
	call := &callMsg{ID: s.proc.nextID(), Method: method, Args: raw, DeadlineNs: timeToWire(deadline)}
	reply := make(chan *returnMsg, 1)

	s.proc.mu.Lock()
	s.proc.calls[call.ID] = reply
	s.proc.mu.Unlock()

	if err := s.proc.send(&message{Call: call}); err != nil {
		return s.proc.died()
	}

	late, stop := overdue(ctx)
	defer stop()

	select {
	case got := <-reply:
		return got.decode(method, out)
	case <-late:
		return fmt.Errorf("%s: %w", method, ctx.Err())
	case <-s.proc.exited:
		select {
		case got := <-reply:
			return got.decode(method, out)
		default:
			return s.proc.died()
		}
	}
}

// overdue is closed once ctx is canceled, or killGrace after its deadline: the
// child has the same one and reports it by itself.
func overdue(ctx context.Context) (<-chan struct{}, func() bool) {
	late := make(chan struct{})

	return late, context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			time.Sleep(killGrace)
		}

		close(late)
	})
}

func (r *returnMsg) decode(method string, out any) error {
	if r.Err != "" {
		return fmt.Errorf("%w: %s", errRemoteSession, r.Err)
	}

	if err := json.Unmarshal(r.Value, out); err != nil {
		return fmt.Errorf("decoding the reply of %s: %w", method, err)
	}

	return nil
}

// Alive reports whether the child still runs.
func (s *Session) Alive() bool { return s.proc.alive() }

// Close ends the session's child and its connections.
func (s *Session) Close() {
	s.once.Do(func() {
		s.proc.finish(s.active)
		s.proc.stop()
	})
}
