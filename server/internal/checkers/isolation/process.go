package isolation

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// killGrace is how long past its timeout a child may take to report before it
// is killed: a library that honors the deadline reports within it. The worker
// waits longer than that before it gives a run up.
const killGrace = time.Second

// How a run ends without a result, besides a *DiedError.
var (
	// ErrRunTimedOut is a child killed because it did not report in time.
	ErrRunTimedOut = errors.New("the check process did not report in time and was killed")
	// ErrRunCanceled is a child killed because the check was canceled.
	ErrRunCanceled = errors.New("the check was canceled")
)

var (
	errNoRun         = errors.New("the check is over")
	errUnknownOp     = errors.New("unknown connection operation")
	errRunFailed     = errors.New("check failed")
	errNoTime        = errors.New("connection timeout")
	errRemoteSession = errors.New("session call failed")
)

// DiedError is a child that died before it reported.
type DiedError struct {
	// Reason says how it died.
	Reason string
}

func (e *DiedError) Error() string {
	return "the server's reply made the check fail: " + e.Reason
}

// run is what a process is busy with, as its parent holds it: the context the
// connections are dialed under, and the connections.
type run struct {
	id     uint64
	ctx    context.Context //nolint:containedctx // The execution's: dials ask for it.
	cancel context.CancelFunc
	dialer checkerdef.ContextDialer
	done   chan *doneMsg

	mu    sync.Mutex
	ended bool
	conns map[uint64]net.Conn
}

// keep registers a connection dialed for the run. A run already over closes it.
func (r *run) keep(id uint64, conn net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.ended {
		return false
	}

	r.conns[id] = conn

	return true
}

func (r *run) conn(id uint64) net.Conn {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.conns[id]
}

// end closes every connection of the run, so nothing the library left behind
// in the child keeps reading.
func (r *run) end() {
	r.cancel()

	r.mu.Lock()
	r.ended = true
	conns := r.conns
	r.conns = nil
	r.mu.Unlock()

	for _, conn := range conns {
		_ = conn.Close()
	}
}

// process is one child, as its parent drives it. It serves one run at a time.
type process struct {
	kind        string
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stderr      *CappedBuffer
	memoryLimit int64
	runs        int

	writeMu sync.Mutex

	mu      sync.Mutex
	seq     uint64
	current *run
	calls   map[uint64]chan *returnMsg

	exited  chan struct{} // closed once the process is over, after waitErr
	waitErr error
}

// startProcess starts a child of kind.
func startProcess(kind string, memoryLimit int64) (*process, error) {
	settings := currentSettings.Load()

	exe := settings.Executable
	if exe == "" {
		var err error
		if exe, err = Executable(); err != nil {
			return nil, err
		}
	}

	// Not a CommandContext: the process may outlive the run that started it.
	cmd := exec.Command(exe) //nolint:noctx // Same.
	cmd.Args[0] = "solidping-check-" + kind
	cmd.Env = childEnv(kind)
	cmd.WaitDelay = killGrace

	proc := &process{
		kind: kind, cmd: cmd, memoryLimit: memoryLimit,
		stderr: &CappedBuffer{Cap: StderrCap},
		calls:  map[uint64]chan *returnMsg{},
		exited: make(chan struct{}),
	}
	cmd.Stderr = proc.stderr

	stdout, err := proc.pipes()
	if err != nil {
		return nil, err
	}

	cleanup, err := ConfigureCmd(cmd, kind, settings.CgroupDir, memoryLimit)
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		cleanup()

		return nil, fmt.Errorf("starting %s: %w", exe, err)
	}

	go proc.read(stdout, cleanup)

	return proc, nil
}

func (p *process) pipes() (io.Reader, error) {
	stdin, err := p.cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin: %w", err)
	}

	p.stdin = stdin

	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout: %w", err)
	}

	return stdout, nil
}

// read serves the child until it leaves.
func (p *process) read(stdout io.Reader, cleanup func()) {
	src := bufio.NewReader(stdout)

	for {
		body, err := ReadFrameBody(src, maxFrameBytes)
		if err != nil {
			break
		}

		msg := &message{}
		if err := json.Unmarshal(body, msg); err != nil {
			break
		}

		p.handle(msg)
	}

	// Closed by the child, which is leaving, or unreadable: over either way.
	// A child that is dying still has its panic to print, so it gets a moment.
	_ = p.stdin.Close()
	timer := time.AfterFunc(killGrace, p.kill)

	p.waitErr = p.cmd.Wait()

	timer.Stop()
	cleanup()
	close(p.exited)
}

func (p *process) handle(msg *message) {
	p.mu.Lock()
	active := p.current
	p.mu.Unlock()

	switch {
	case msg.Op != nil:
		// A goroutine per operation: a read waits for the server.
		go p.serve(active, msg.Op)
	case msg.Done != nil:
		if active != nil && active.id == msg.Done.Run {
			active.done <- msg.Done
		}
	case msg.Return != nil:
		p.mu.Lock()
		waiting := p.calls[msg.Return.ID]
		delete(p.calls, msg.Return.ID)
		p.mu.Unlock()

		if waiting != nil {
			waiting <- msg.Return
		}
	}
}

// serve runs one operation the child asked for. One from a goroutine a past
// run left behind is refused: it must not use the current run's dialer.
func (p *process) serve(active *run, operation *opMsg) {
	reply := &replyMsg{}

	switch {
	case active == nil || active.id != operation.Run:
		reply.Err = encodeError(fmt.Errorf("%w: %w", errNoRun, net.ErrClosed))
	case operation.Kind == opDial:
		reply = p.dial(active, operation)
	default:
		conn := active.conn(operation.Conn)
		if conn == nil {
			reply.Err = encodeError(net.ErrClosed)
		} else {
			reply = connOp(conn, operation)
		}
	}

	reply.ID = operation.ID

	// A failure means the child is gone, which read sees.
	_ = p.send(&message{Reply: reply})
}

func (p *process) dial(active *run, operation *opMsg) *replyMsg {
	ctx := active.ctx

	if operation.TimeNs != 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithDeadline(ctx, timeFromWire(operation.TimeNs))
		defer cancel()
	}

	conn, err := active.dialer.DialContext(ctx, operation.Network, operation.Addr)
	if err != nil {
		return &replyMsg{Err: encodeError(err)}
	}

	connID := p.nextID()
	if !active.keep(connID, conn) {
		_ = conn.Close()

		return &replyMsg{Err: encodeError(errNoRun)}
	}

	return &replyMsg{Conn: connID, Local: encodeAddr(conn.LocalAddr()), Remote: encodeAddr(conn.RemoteAddr())}
}

// connOp runs an operation on a connection.
func connOp(conn net.Conn, operation *opMsg) *replyMsg {
	reply := &replyMsg{}

	var err error

	switch operation.Kind {
	case opRead:
		buf := make([]byte, maxReadBytes)

		var count int

		count, err = conn.Read(buf)
		reply.Data = buf[:count]
	case opWrite:
		reply.N, err = conn.Write(operation.Data)
	case opClose:
		err = conn.Close()
	case opDeadline:
		err = setDeadline(conn, operation)
	case opDial:
		fallthrough
	default:
		err = errUnknownOp
	}

	reply.Err = encodeError(err)

	return reply
}

func setDeadline(conn net.Conn, operation *opMsg) error {
	deadline := timeFromWire(operation.TimeNs)

	//nolint:wrapcheck // The connection's own error is what the library expects.
	switch {
	case operation.ForRead && operation.ForWrite:
		return conn.SetDeadline(deadline)
	case operation.ForRead:
		return conn.SetReadDeadline(deadline)
	default:
		return conn.SetWriteDeadline(deadline)
	}
}

func (p *process) nextID() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.seq++

	return p.seq
}

func (p *process) send(msg *message) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	return WriteFrame(p.stdin, msg)
}

// request is a run to start.
type request struct {
	config        json.RawMessage
	dialer        checkerdef.ContextDialer
	tunneled      bool
	forcedCapture bool
	// timeout is the check's own, which the child applies too; 0 when the
	// context's deadline is the only one.
	timeout time.Duration
}

// begin hands a run to the child.
func (p *process) begin(ctx context.Context, req *request) (*run, error) {
	runCtx, cancel := context.WithCancel(ctx)
	active := &run{
		id: p.nextID(), ctx: runCtx, cancel: cancel, dialer: req.dialer,
		done: make(chan *doneMsg, 1), conns: map[uint64]net.Conn{},
	}

	p.runs++
	p.stderr.Reset()

	p.mu.Lock()
	p.current = active
	p.mu.Unlock()

	deadline, _ := ctx.Deadline()

	if err := p.send(&message{Run: &runMsg{
		ID: active.id, Config: req.config, DeadlineNs: timeToWire(deadline), MemoryLimit: p.memoryLimit,
		Tunneled: req.tunneled, ForcedCapture: req.forcedCapture,
	}}); err != nil {
		p.finish(active)

		return nil, p.died()
	}

	return active, nil
}

// finish ends a run and closes its connections.
func (p *process) finish(active *run) {
	p.mu.Lock()
	p.current = nil
	p.mu.Unlock()

	active.end()
}

// wait returns what the run reported, or why it did not: a *DiedError,
// ErrRunTimedOut or ErrRunCanceled. The process is dead in these cases.
func (p *process) wait(ctx context.Context, active *run, timeout time.Duration) (*doneMsg, error) {
	killAfter := make(<-chan time.Time)

	if limit, ok := timeLeft(ctx, timeout); ok {
		timer := time.NewTimer(limit + killGrace)
		defer timer.Stop()

		killAfter = timer.C
	}

	canceled := ctx.Done()

	for {
		select {
		case done := <-active.done:
			return done, nil
		case <-p.exited:
			select {
			case done := <-active.done:
				return done, nil
			default:
				return nil, p.died()
			}
		case <-killAfter:
			p.kill()

			return nil, ErrRunTimedOut
		case <-canceled:
			if errors.Is(ctx.Err(), context.Canceled) {
				p.kill()

				return nil, ErrRunCanceled
			}

			// The deadline: the child applies it too, and reports.
			canceled = nil
		}
	}
}

// timeLeft is how long the run may take: the check's timeout, or what is left
// before the context's deadline when that is shorter.
func timeLeft(ctx context.Context, timeout time.Duration) (time.Duration, bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return timeout, timeout > 0
	}

	left := time.Until(deadline)
	if timeout > 0 {
		left = min(left, timeout)
	}

	return left, true
}

// died waits for the end of the process and says how it ended.
func (p *process) died() *DiedError {
	<-p.exited

	stderr := p.stderr.String()
	if DiedOutOfMemory(stderr, p.waitErr) {
		return &DiedError{Reason: fmt.Sprintf(
			"the check process used more than its %d MiB memory limit", p.memoryLimit/BytesPerMiB)}
	}

	reason := "the check process exited unexpectedly"
	if line := DeathLine(stderr); line != "" {
		reason = "the check process crashed (" + line + ")"
	}

	return &DiedError{Reason: reason}
}

func (p *process) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *process) kill() {
	_ = p.cmd.Process.Kill()
}

// stop lets an idle child leave by itself, and kills it if it does not.
func (p *process) stop() {
	_ = p.stdin.Close()

	timer := time.AfterFunc(killGrace, p.kill)

	<-p.exited
	timer.Stop()
}
