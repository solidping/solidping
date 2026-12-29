package checkrdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkrdp/config"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

// An authenticated session lives in a child process (spec 2026-12-29-02): the
// RDP library parses what the server sends in goroutines of its own, where
// nothing recovers a panic. This file is both sides of it: remoteSession is
// what the check and the js scripts drive, serveSession the child's end.

// sessionKind names the child that holds one session.
const sessionKind = "rdp-session"

// endTimeout bounds the end of a session, which has its own time: the check's
// may be over.
const endTimeout = 5 * time.Second

//nolint:gochecknoinits // The child entry point must run before main.
func init() {
	isolation.ServeSession(sessionKind, serveSession)
}

// openRequest is what the child needs to open a session.
type openRequest struct {
	Config *checkconfig.RDPConfig `json:"config"`
	Width  int                    `json:"width"`
	Height int                    `json:"height"`
}

// Methods of a session, as they cross to the child.
const (
	methodStable      = "waitForStable"
	methodChange      = "waitForChange"
	methodClick       = "click"
	methodRightClick  = "rightClick"
	methodDoubleClick = "doubleClick"
	methodMove        = "move"
	methodType        = "type"
	methodKey         = "key"
	methodPixel       = "pixel"
	methodRegionHash  = "regionHash"
	methodScreenshot  = "screenshot"
	methodLogoff      = "logoff"
)

// callArgs are the arguments of any method.
type callArgs struct {
	Numbers  []int         `json:"numbers,omitempty"`
	Text     string        `json:"text,omitempty"`
	Duration time.Duration `json:"duration,omitempty"`
}

// callReply is what any method, or the opening, returns.
type callReply struct {
	Err   *remoteError `json:"err,omitempty"`
	Pixel PixelColor   `json:"pixel"`
	Hash  uint64       `json:"hash,omitempty"`
	Image []byte       `json:"image,omitempty"`
}

// authCodePrefix starts the code of an AuthFailureError.
const authCodePrefix = "auth:"

// remoteError is an error of a session. Code is the identity callers test for.
type remoteError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// sessionErrors are the errors callers compare with.
//
//nolint:gochecknoglobals // Fixed list.
var sessionErrors = map[string]error{
	"dead":        ErrSessionDead,
	"not-ready":   ErrNotReady,
	"no-change":   ErrChangeTimedOut,
	"no-frame":    ErrNoFrame,
	"unknown-key": ErrUnknownKey,
}

func encodeSessionError(err error) *remoteError {
	if err == nil {
		return nil
	}

	var authErr *AuthFailureError
	if errors.As(err, &authErr) {
		return &remoteError{Code: authCodePrefix + authErr.Code(), Message: err.Error()}
	}

	for code, known := range sessionErrors {
		if errors.Is(err, known) {
			return &remoteError{Code: code, Message: err.Error()}
		}
	}

	return &remoteError{Message: err.Error()}
}

// Err rebuilds the error in the worker.
func (e *remoteError) Err() error {
	if e == nil {
		return nil
	}

	if reason, ok := strings.CutPrefix(e.Code, authCodePrefix); ok {
		return &AuthFailureError{Reason: authFailure(reason), Msg: e.Message}
	}

	known := sessionErrors[e.Code]
	if known == nil {
		return errors.New(e.Message) //nolint:err113 // Rebuilt from the child's message.
	}

	if detail, ok := strings.CutPrefix(e.Message, known.Error()); ok {
		if detail == "" {
			return known
		}

		return fmt.Errorf("%w%s", known, detail)
	}

	return known
}

// serveSession opens the session in the child and serves its methods.
func serveSession(ctx context.Context, raw json.RawMessage) (isolation.Handler, any, error) {
	req := &openRequest{}
	if err := json.Unmarshal(raw, req); err != nil {
		return nil, nil, fmt.Errorf("decoding the session: %w", err)
	}

	session, err := openRDPSessionLogged(ctx, req.Config, req.Width, req.Height)
	if err != nil {
		return nil, &callReply{Err: encodeSessionError(err)}, nil
	}

	return sessionHandler(session), &callReply{}, nil
}

// sessionHandler serves the methods of session.
func sessionHandler(session RDPSession) isolation.Handler {
	return func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		args := &callArgs{}
		if err := json.Unmarshal(raw, args); err != nil {
			return nil, fmt.Errorf("decoding the arguments: %w", err)
		}

		// Always four numbers, so a method reads its own without a check.
		args.Numbers = append(args.Numbers, make([]int, regionNumbers)...)

		reply := &callReply{}
		reply.Err = encodeSessionError(callSession(ctx, session, method, args, reply))

		return reply, nil
	}
}

// regionNumbers is how many numbers the longest call takes (a region).
const regionNumbers = 4

var errUnknownMethod = errors.New("unknown RDP session method")

func callSession(ctx context.Context, session RDPSession, method string, args *callArgs, reply *callReply) error {
	nums := args.Numbers

	var err error

	switch method {
	case methodStable:
		err = session.WaitForStable(ctx, args.Duration)
	case methodChange:
		err = session.WaitForChange(ctx, args.Duration)
	case methodClick:
		err = session.Click(nums[0], nums[1])
	case methodRightClick:
		err = session.RightClick(nums[0], nums[1])
	case methodDoubleClick:
		err = session.DoubleClick(nums[0], nums[1])
	case methodMove:
		err = session.Move(nums[0], nums[1])
	case methodType:
		err = session.Type(args.Text)
	case methodKey:
		err = session.Key(args.Text)
	case methodPixel:
		reply.Pixel, err = session.Pixel(nums[0], nums[1])
	case methodRegionHash:
		reply.Hash, err = session.RegionHash(nums[0], nums[1], nums[2], nums[3])
	case methodScreenshot:
		reply.Image, err = session.ScreenshotPNG()
	case methodLogoff:
		err = session.EndLogoff()
	default:
		err = fmt.Errorf("%w: %s", errUnknownMethod, method)
	}

	return err
}

// openRDPSession connects and logs on, in a child process. conn is the caller's
// pre-dialed connection, or nil to dial the target from here under ctx's rules.
func openRDPSession(
	ctx context.Context,
	cfg *checkconfig.RDPConfig,
	width, height int,
	conn net.Conn,
) (RDPSession, error) {
	// The concurrency cap lives here, around the whole session, and its wait
	// counts against the caller's context — an execution that never gets a
	// slot reports a timeout rather than queueing invisibly.
	release, acquired := acquireRDPSlot(ctx)
	if !acquired {
		closeConn(conn)

		return nil, ErrSlotTimeout
	}

	width, height = sessionGeometry(width, height)
	reply := &callReply{}

	// The desktop and its copy while a capture is encoded, 4 bytes a pixel.
	const bytesPerPixel, copies = 4, 2

	child, err := isolation.OpenSession(ctx, sessionKind,
		&openRequest{Config: cfg, Width: width, Height: height},
		sessionDialer(ctx, conn), int64(width)*int64(height)*bytesPerPixel*copies, reply)
	if err == nil {
		if err = reply.Err.Err(); err != nil {
			child.Close()
		}
	}

	if err != nil {
		closeConn(conn)
		release()

		if errors.Is(err, isolation.ErrRunTimedOut) || errors.Is(err, isolation.ErrRunCanceled) {
			return nil, authFailuref(AuthTimedOut, err)
		}

		return nil, err
	}

	return &remoteSession{ctx: ctx, child: child, release: release}, nil
}

func closeConn(conn net.Conn) {
	if conn != nil {
		_ = conn.Close()
	}
}

// sessionDialer dials for the child. A supplied connection is used once: a
// server redirection triggers a second dial, which it cannot honor — that
// surfaces as the redirect error it is rather than a mysterious hang.
func sessionDialer(ctx context.Context, conn net.Conn) checkerdef.ContextDialer {
	if conn == nil {
		// The tunnel, the egress guard (spec 2026-09-25-19) or a plain dial.
		return checkerdef.NoLocalSocketDialer(checkerdef.OutboundDialerOr(ctx, &net.Dialer{}))
	}

	var once sync.Once

	return checkerdef.DialerFunc(func(context.Context, string, string) (net.Conn, error) {
		var supplied net.Conn

		once.Do(func() { supplied = conn })

		if supplied == nil {
			return nil, errRedirectWithSuppliedConn
		}

		return supplied, nil
	})
}

// remoteSession is a session its child process holds.
type remoteSession struct {
	// ctx is the execution's: it bounds the methods that take none.
	ctx   context.Context //nolint:containedctx // Same.
	child *isolation.Session
	// release returns the concurrency slot. Called exactly once, by close.
	release func()
	once    sync.Once
}

func (s *remoteSession) call(ctx context.Context, method string, args *callArgs) (*callReply, error) {
	reply := &callReply{}

	err := s.child.Call(ctx, method, args, reply)
	if err == nil {
		err = reply.Err.Err()
	}

	var died *isolation.DiedError
	if errors.As(err, &died) {
		// Infrastructure: the session is gone, and the message says why.
		err = fmt.Errorf("%w: %w", ErrSessionDead, died)
	}

	return reply, err
}

// input runs a method that only succeeds or fails.
func (s *remoteSession) input(method string, args *callArgs) error {
	_, err := s.call(s.ctx, method, args)

	return err
}

// WaitForStable implements RDPSession.
func (s *remoteSession) WaitForStable(ctx context.Context, quiet time.Duration) error {
	_, err := s.call(ctx, methodStable, &callArgs{Duration: quiet})
	if err != nil && ctx.Err() != nil {
		return authFailuref(AuthTimedOut, err)
	}

	return err
}

// WaitForChange implements RDPSession.
func (s *remoteSession) WaitForChange(ctx context.Context, timeout time.Duration) error {
	_, err := s.call(ctx, methodChange, &callArgs{Duration: timeout})
	if err != nil && ctx.Err() != nil {
		return ErrChangeTimedOut
	}

	return err
}

// Click implements RDPSession.
func (s *remoteSession) Click(x, y int) error {
	return s.input(methodClick, &callArgs{Numbers: []int{x, y}})
}

// RightClick implements RDPSession.
func (s *remoteSession) RightClick(x, y int) error {
	return s.input(methodRightClick, &callArgs{Numbers: []int{x, y}})
}

// DoubleClick implements RDPSession.
func (s *remoteSession) DoubleClick(x, y int) error {
	return s.input(methodDoubleClick, &callArgs{Numbers: []int{x, y}})
}

// Move implements RDPSession.
func (s *remoteSession) Move(x, y int) error {
	return s.input(methodMove, &callArgs{Numbers: []int{x, y}})
}

// Type implements RDPSession.
func (s *remoteSession) Type(text string) error {
	return s.input(methodType, &callArgs{Text: text})
}

// Key implements RDPSession.
func (s *remoteSession) Key(key string) error {
	return s.input(methodKey, &callArgs{Text: key})
}

// Pixel implements RDPSession.
func (s *remoteSession) Pixel(x, y int) (PixelColor, error) {
	reply, err := s.call(s.ctx, methodPixel, &callArgs{Numbers: []int{x, y}})

	return reply.Pixel, err
}

// RegionHash implements RDPSession.
func (s *remoteSession) RegionHash(x, y, w, h int) (uint64, error) {
	reply, err := s.call(s.ctx, methodRegionHash, &callArgs{Numbers: []int{x, y, w, h}})

	return reply.Hash, err
}

// ScreenshotPNG implements RDPSession.
func (s *remoteSession) ScreenshotPNG() ([]byte, error) {
	reply, err := s.call(s.ctx, methodScreenshot, &callArgs{})

	return reply.Image, err
}

// EndLogoff implements RDPSession.
func (s *remoteSession) EndLogoff() error {
	if s.Closed() {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()

	_, err := s.call(ctx, methodLogoff, &callArgs{})
	s.close()

	return err
}

// EndDisconnect implements RDPSession: without its connection, the session
// stays on the server until its idle policy ends it.
func (s *remoteSession) EndDisconnect() { s.close() }

// Closed implements RDPSession. A session whose child died gives its slot back
// here: nobody ends a session that is closed.
func (s *remoteSession) Closed() bool {
	if s.child.Alive() {
		return false
	}

	s.close()

	return true
}

func (s *remoteSession) close() {
	s.once.Do(func() {
		s.child.Close()
		s.release()
	})
}

var _ RDPSession = (*remoteSession)(nil)
