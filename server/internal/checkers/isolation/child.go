package isolation

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// Test hooks: a test binary collecting coverage runs its children from
// TestMain instead of init (see the isolationtest package), with childExtraEnv
// added to their environment.
//
//nolint:gochecknoglobals // Test hooks, set before init runs.
var (
	childDeferred bool
	childServe    func() int
	childExtraEnv []string
)

// DeferChildren makes the children of this binary run from ServeDeferred
// instead of Serve, with env added to their environment. For tests, before any
// init runs.
func DeferChildren(env ...string) {
	childDeferred = true
	childExtraEnv = env
}

// ServeDeferred runs the child Serve deferred. It reports false when this
// process is not a child.
func ServeDeferred() (int, bool) {
	if childServe == nil {
		return 0, false
	}

	return childServe(), true
}

// RunFunc runs a check in the child: config is the JSON of its config struct,
// and every connection must be dialed through ctx's dialer.
type RunFunc func(ctx context.Context, config json.RawMessage) (*checkerdef.Result, error)

// Handler serves the calls of the parent on a session the child holds.
type Handler func(ctx context.Context, method string, args json.RawMessage) (any, error)

// OpenFunc opens a session in the child. value is handed to the parent; a nil
// handler means the session did not open, and value says why.
type OpenFunc func(ctx context.Context, config json.RawMessage) (handler Handler, value any, err error)

// Serve is the hidden subcommand of a checker's package: called from its init,
// it does nothing in a normal process, and in one started with EnvChild set to
// kind it runs the checks its parent sends and exits. That happens before main,
// and maybe before other inits of the package: whatever run needs is set by a
// package variable, or earlier in the same init.
func Serve(kind checkerdef.CheckType, run RunFunc) {
	serve(string(kind), func(ctx context.Context, _ *childLink, msg *runMsg) *doneMsg {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()

		result, err := run(ctx, msg.Config)
		if err != nil {
			return &doneMsg{Err: err.Error()}
		}

		encoded, err := encodeResult(result)
		if err != nil {
			return &doneMsg{Err: err.Error()}
		}

		return &doneMsg{Result: encoded}
	})
}

// ServeSession is Serve for a child that holds a session its parent drives.
func ServeSession(kind string, open OpenFunc) {
	serve(kind, func(ctx context.Context, link *childLink, msg *runMsg) *doneMsg {
		handler, value, err := open(ctx, msg.Config)
		if err != nil {
			return &doneMsg{Err: err.Error()}
		}

		encoded, err := json.Marshal(value)
		if err != nil {
			return &doneMsg{Err: err.Error()}
		}

		link.setHandler(ctx, handler)

		return &doneMsg{Value: encoded}
	})
}

// runner is one run in the child.
type runner func(ctx context.Context, link *childLink, msg *runMsg) *doneMsg

func serve(kind string, run runner) {
	if os.Getenv(EnvChild) != kind {
		return
	}

	child := func() int {
		stdout := os.Stdout
		// Stray prints go to stderr: stdout carries the channel only.
		os.Stdout = os.Stderr

		return serveChild(os.Stdin, stdout, run, LimitMemory)
	}

	if childDeferred {
		childServe = child

		return
	}

	os.Exit(child())
}

// childLink is the child's side of the channel.
type childLink struct {
	writeMu sync.Mutex
	out     io.Writer

	mu         sync.Mutex
	seq        uint64
	waiting    map[uint64]chan *replyMsg
	handler    Handler
	endSession context.CancelFunc
	handlerCtx context.Context //nolint:containedctx // The session's, for the calls it serves.
}

// serveChild answers the parent until it closes the channel. A run, or a call,
// has its goroutine, so the channel is read all along: the replies to a run's
// reads and writes come over it.
func serveChild(stdin io.Reader, stdout io.Writer, run runner, limitMemory func(int64)) int {
	link := &childLink{out: stdout, waiting: map[uint64]chan *replyMsg{}}
	src := bufio.NewReader(stdin)
	limited := sync.Once{}

	for {
		body, err := ReadFrameBody(src, maxFrameBytes)
		if err != nil {
			return 0 // The parent is done with this child, or gone.
		}

		msg := &message{}
		if err := json.Unmarshal(body, msg); err != nil {
			fmt.Fprintln(os.Stderr, "solidping child: decoding a message:", err)

			return 1
		}

		switch {
		case msg.Run != nil:
			limited.Do(func() { limitMemory(msg.Run.MemoryLimit) })

			go link.run(run, msg.Run)
		case msg.Reply != nil:
			link.deliver(msg.Reply)
		case msg.Call != nil:
			go link.serveCall(msg.Call)
		}
	}
}

// run runs one check and reports. Nothing recovers a panic here: the parent
// sees the process die and reports it.
func (l *childLink) run(run runner, msg *runMsg) {
	ctx, cancel := context.WithCancel(context.Background())

	if msg.DeadlineNs != 0 {
		cancel()

		ctx, cancel = context.WithDeadline(context.Background(), time.Unix(0, msg.DeadlineNs))
	}

	if msg.ForcedCapture {
		ctx = checkerdef.WithForcedCapture(ctx)
	}

	ctx = checkerdef.WithRelayDialer(ctx, &childDialer{link: l, run: msg.ID}, msg.Tunneled)

	done := run(ctx, l, msg)
	done.Run = msg.ID

	// A session outlives its opening: its context ends with its deadline, or
	// with the child.
	if l.hasSession() {
		l.endSession = cancel
	} else {
		cancel()
	}

	if PeakedOverLimit(msg.MemoryLimit) {
		os.Exit(ExitMemory)
	}

	l.send(&message{Done: done})
}

func (l *childLink) hasSession() bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.handler != nil
}

func (l *childLink) setHandler(ctx context.Context, handler Handler) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.handler, l.handlerCtx = handler, ctx
}

// serveCall runs one method of the session.
func (l *childLink) serveCall(call *callMsg) {
	l.mu.Lock()
	handler, ctx := l.handler, l.handlerCtx
	l.mu.Unlock()

	out := &returnMsg{ID: call.ID}

	if handler == nil {
		out.Err = "no session is open"
		l.send(&message{Return: out})

		return
	}

	if call.DeadlineNs != 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithDeadline(ctx, time.Unix(0, call.DeadlineNs))
		defer cancel()
	}

	value, err := handler(ctx, call.Method, call.Args)
	if err == nil {
		out.Value, err = json.Marshal(value)
	}

	if err != nil {
		out.Err = err.Error()
	}

	l.send(&message{Return: out})
}

// send writes a frame. A failure means the parent is gone: the read side sees
// it too and ends the process.
func (l *childLink) send(msg *message) {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()

	if err := WriteFrame(l.out, msg); err != nil {
		fmt.Fprintln(os.Stderr, "solidping child:", err)
	}
}

// ask sends op and returns the channel its reply comes on.
func (l *childLink) ask(operation *opMsg) <-chan *replyMsg {
	reply := make(chan *replyMsg, 1)

	l.mu.Lock()
	l.seq++
	operation.ID = l.seq
	l.waiting[operation.ID] = reply
	l.mu.Unlock()

	l.send(&message{Op: operation})

	return reply
}

func (l *childLink) deliver(reply *replyMsg) {
	l.mu.Lock()
	waiting := l.waiting[reply.ID]
	delete(l.waiting, reply.ID)
	l.mu.Unlock()

	if waiting != nil {
		waiting <- reply
	}
}
