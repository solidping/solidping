// Package relaytunnel turns a private location into a tunnel hop: a
// checkerdef.ContextDialer whose connections are opened, from inside the
// location's network, by an agent that relays them (package relay). The check
// itself runs on a server.
//
// The agent decides what it connects to: its list of allowed addresses is its
// own, and nothing here can change it.
package relaytunnel

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/regions"
	"github.com/fclairamb/solidping/server/internal/relay"
)

var (
	// ErrNoRelay means that no agent of the location relays connections.
	ErrNoRelay = errors.New("no agent of this private location relays connections: " +
		"allow the address on the agent's own setup page first")
	// ErrNotConfigured means that this process cannot use a private location as
	// a tunnel: a wiring bug.
	ErrNotConfigured = errors.New("private locations cannot be used as a tunnel here")
	// ErrUnsupportedNetwork means a non-TCP dial was asked of the tunnel.
	ErrUnsupportedNetwork = errors.New("only TCP can go through a private location")
)

// Error wraps every failure of the location itself, as opposed to the target's.
// Op is the stage: "connect" (reaching an agent) or "forward" (one connection
// through it).
type Error struct {
	Op  string
	Err error
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %v", e.Op, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

const (
	opConnect = "connect"
	opForward = "forward"
)

// AgentLister reads the agents of a location (db.Service has it).
type AgentLister interface {
	ListActiveAgentsByRegion(ctx context.Context, orgUID, region string) ([]*models.Agent, error)
}

// Router finds the agents of a location, wherever they are connected.
type Router struct {
	Agents AgentLister
	// Hub holds the agents connected to this process.
	Hub *relay.Hub
	// Tickets opens the other servers.
	Tickets relay.Tickets
}

// Location is a private location used as a tunnel.
type Location struct {
	OrgUID string
	// Region is the location's `@<slug>`.
	Region string
}

// Timings is what the agent and the server measured on the first connection
// the check opened.
type Timings struct {
	// Agent is the name of the agent that opened it.
	Agent string
	// Lookup and Connect are how long the agent took to resolve the name and to
	// connect to the target.
	Lookup  time.Duration
	Connect time.Duration
	// RoundTrip is the rest: the way to the agent and back.
	RoundTrip time.Duration
}

// link is a connection to one agent: its own, or one through its server.
type link interface {
	Open(ctx context.Context, req *relay.OpenRequest) (*relay.Stream, *relay.OpenResult, error)
}

// Dialer opens connections through a location, for one execution of a check.
type Dialer struct {
	router   *Router
	location Location
	checkUID string
	// until ends the connections, zero for connections kept between two runs.
	until time.Time
	// agents that can relay, in the order they are tried.
	agents []*models.Agent

	mu      sync.Mutex
	links   map[string]link
	streams []*relay.Stream
	remotes []*relay.Remote
	failure error
	timings *Timings
}

type keptCtxKeyType struct{}

//nolint:gochecknoglobals // sentinel value for a context key
var keptCtxKey = keptCtxKeyType{}

// WithKeptConnection says that the check keeps its connection after its run, so
// that the end of the run is not a limit for it.
func WithKeptConnection(ctx context.Context) context.Context {
	return context.WithValue(ctx, keptCtxKey, true)
}

// Dial finds an agent of the location that relays connections and is
// connected. An error that matches relay.ErrOffline means that there are some,
// none of them connected.
func Dial(ctx context.Context, router *Router, location Location) (*Dialer, error) {
	if router == nil {
		return nil, &Error{Op: opConnect, Err: ErrNotConfigured}
	}

	agents, err := router.Agents.ListActiveAgentsByRegion(ctx, location.OrgUID, location.Region)
	if err != nil {
		return nil, &Error{Op: opConnect, Err: err}
	}

	dialer := &Dialer{
		router: router, location: location, checkUID: checkerdef.CheckUIDFrom(ctx), links: map[string]link{},
	}

	for _, agent := range agents {
		if agent.Description.Relays() {
			dialer.agents = append(dialer.agents, agent)
		}
	}

	if len(dialer.agents) == 0 {
		return nil, &Error{Op: opConnect, Err: fmt.Errorf("%w (%s)", ErrNoRelay, location.Region)}
	}

	dialer.order()

	if kept, _ := ctx.Value(keptCtxKey).(bool); !kept {
		dialer.until, _ = ctx.Deadline()
	}

	for _, agent := range dialer.agents {
		if _, err = dialer.link(ctx, agent); err == nil {
			return dialer, nil
		}
	}

	return nil, &Error{Op: opConnect, Err: err}
}

// order spreads the checks of a location over its agents, a check staying on
// the same one.
func (d *Dialer) order() {
	rank := func(agent *models.Agent) uint64 {
		sum := fnv.New64a()
		_, _ = sum.Write([]byte(d.checkUID + agent.UID))

		return sum.Sum64()
	}

	slices.SortFunc(d.agents, func(a, b *models.Agent) int {
		if rank(a) < rank(b) {
			return -1
		}

		return 1
	})
}

// link returns the connection to an agent, opened when needed. The error is
// always a relay.ErrOffline.
func (d *Dialer) link(ctx context.Context, agent *models.Agent) (link, error) {
	d.mu.Lock()
	known := d.links[agent.UID]
	d.mu.Unlock()

	if known != nil {
		return known, nil
	}

	if mux := d.router.Hub.Get(d.location.OrgUID, agent.UID); mux != nil {
		d.mu.Lock()
		d.links[agent.UID] = mux
		d.mu.Unlock()

		return mux, nil
	}

	if agent.ServerURL == nil || *agent.ServerURL == "" ||
		!regions.IsAgentLive(agent.Status, agent.LastSeenAt, agent.MaxIdleSeconds(), time.Now()) {
		return nil, relay.ErrOffline
	}

	ticket, err := d.router.Tickets.Sign(ctx, d.location.OrgUID, agent.UID, d.checkUID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", relay.ErrOffline, err)
	}

	remote, err := relay.DialRemote(ctx, *agent.ServerURL, ticket)
	if err != nil {
		// The agent moved, or its server is restarting. A server that can never
		// be reached from here is a wrong SP_INTERNAL_URL.
		if !errors.Is(err, relay.ErrNotHere) {
			slog.WarnContext(ctx, "Cannot reach the server an agent is connected to",
				"server_url", *agent.ServerURL, "agent", agent.UID, "error", err)
		}

		return nil, fmt.Errorf("%w: %w", relay.ErrOffline, err)
	}

	d.mu.Lock()
	d.links[agent.UID] = remote
	d.remotes = append(d.remotes, remote)
	d.mu.Unlock()

	return remote, nil
}

// DialContext opens a connection to addr through the location. A host name is
// resolved there.
func (d *Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedNetwork, network)
	}

	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}

	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, &net.AddrError{Err: "invalid port", Addr: addr}
	}

	conn, err := d.open(ctx, &relay.OpenRequest{Network: relay.NetworkTCP, Host: host, Port: uint16(port)})
	if err == nil {
		return conn, nil
	}

	var failure *relay.Error
	if errors.As(err, &failure) && failure.Reason.AboutTarget() {
		return nil, relay.DialError(addr, failure)
	}

	// The check is over, not the location's fault.
	if errors.Is(err, context.Canceled) {
		return nil, err
	}

	forwardErr := &Error{Op: opForward, Err: fmt.Errorf("%s: %w", addr, err)}
	d.record(forwardErr)

	return nil, forwardErr
}

// open tries the agents in turn: one may be gone, and each has its own list of
// allowed addresses.
func (d *Dialer) open(ctx context.Context, req *relay.OpenRequest) (net.Conn, error) {
	var refusal error

	for _, agent := range d.agents {
		through, err := d.link(ctx, agent)
		if err != nil {
			continue
		}

		if !d.until.IsZero() {
			req.Limit = max(time.Until(d.until), time.Millisecond)
		}

		started := time.Now()
		stream, result, err := through.Open(ctx, req)

		if err == nil {
			d.opened(agent, stream, result, time.Since(started))

			return stream, nil
		}

		if errors.Is(err, relay.ErrOffline) {
			d.drop(agent)

			continue
		}

		var failure *relay.Error
		if !errors.As(err, &failure) || failure.Reason != relay.ReasonNotAllowed {
			return nil, err
		}

		refusal = err
	}

	if refusal != nil {
		return nil, refusal
	}

	return nil, relay.ErrOffline
}

func (d *Dialer) opened(agent *models.Agent, stream *relay.Stream, result *relay.OpenResult, took time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.streams = append(d.streams, stream)

	if d.timings == nil {
		d.timings = &Timings{
			Agent: agent.Name, Lookup: result.Lookup, Connect: result.Connect,
			RoundTrip: max(0, took-result.Lookup-result.Connect),
		}
	}
}

// drop forgets a lost connection.
func (d *Dialer) drop(agent *models.Agent) {
	d.mu.Lock()
	defer d.mu.Unlock()

	delete(d.links, agent.UID)
}

func (d *Dialer) record(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.failure == nil {
		d.failure = err
	}
}

// TunnelFailure returns the first failure of the location observed while
// forwarding, or nil.
func (d *Dialer) TunnelFailure() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.failure != nil {
		return d.failure
	}

	for _, stream := range d.streams {
		if stream.Lost() {
			return &Error{Op: opForward, Err: relay.ErrOffline}
		}
	}

	return nil
}

// Timings returns what was measured on the first connection, nil when none was
// opened.
func (d *Dialer) Timings() *Timings {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.timings
}

// Close ends every connection opened through the location.
func (d *Dialer) Close() error {
	d.mu.Lock()
	streams, remotes := d.streams, d.remotes
	d.streams, d.remotes, d.links = nil, nil, map[string]link{}
	d.mu.Unlock()

	for _, stream := range streams {
		_ = stream.Close()
	}

	for _, remote := range remotes {
		remote.Close()
	}

	return nil
}
