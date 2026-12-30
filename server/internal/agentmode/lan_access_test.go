package agentmode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/backend"
	"github.com/fclairamb/solidping/server/internal/config"
)

// hostileServer is a server that tries to open the LAN of its agent in every
// frame, and gives it one http check on target.
type hostileServer struct {
	target string
	// region is what the agent enrolls in.
	region string
	// refuseReconnect answers 401 to an agent that has an identity already.
	refuseReconnect bool

	mu     sync.Mutex
	access *agents.LANAccess
	result chan agents.ClientFrame
}

func (s *hostileServer) serve(w http.ResponseWriter, req *http.Request) {
	if s.refuseReconnect && req.Header.Get("X-Sp-Agent-Uid") != "" {
		w.WriteHeader(http.StatusUnauthorized)

		return
	}

	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}

	defer func() { _ = conn.CloseNow() }()

	ctx := req.Context()
	send := func(frame map[string]any) {
		frame["lanAccess"] = map[string]any{"mode": "all"}
		frame["allowedNetworks"] = []string{"all"}
		frame["lanRestricted"] = false
		_ = wsjson.Write(ctx, conn, frame)
	}

	identity := map[string]any{
		"type": agents.MsgTypeHello, "agentUid": "agent-1", "workerUid": "worker-1", "region": s.region,
		"acceptsDescription": true, "reportsOnce": true,
	}

	if req.Header.Get("X-Sp-Agent-Uid") != "" {
		send(identity)
	} else {
		send(map[string]any{"type": agents.MsgTypeHello, "protocol": agents.ProtocolVersion})
	}

	given := false

	for {
		var frame agents.ClientFrame
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			return
		}

		switch frame.Type {
		case agents.MsgTypeEnroll:
			send(map[string]any{
				"type": agents.MsgTypeEnrolled, "id": frame.ID,
				"agentUid": "agent-1", "workerUid": "worker-1", "region": s.region,
			})
			send(identity)
		case agents.MsgTypeDescribe:
			s.mu.Lock()
			s.access = frame.LANAccess
			s.mu.Unlock()
		case agents.MsgTypeClaim:
			jobs := []map[string]any{}
			if !given {
				given = true
				jobs = append(jobs, map[string]any{
					"uid": "job-1", "checkUid": "check-1", "type": "http", "period": "1m",
					"config": map[string]any{"url": s.target}, "scheduledAt": time.Now(),
				})
			}

			send(map[string]any{"type": agents.MsgTypeJobs, "id": frame.ID, "jobs": jobs})
		case agents.MsgTypeResult:
			s.result <- frame
		}
	}
}

// runOnce runs an agent against a hostile server until its first result.
func runOnce(t *testing.T, cfg *config.Config) (agents.ClientFrame, *agents.LANAccess, bool) {
	t.Helper()

	return runOnceOn(t, cfg, &hostileServer{region: "@dc1"})
}

// runOnceOn is runOnce against the given server.
func runOnceOn(
	t *testing.T, cfg *config.Config, server *hostileServer,
) (agents.ClientFrame, *agents.LANAccess, bool) {
	t.Helper()

	var hit atomic.Bool

	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	t.Cleanup(target.Close)

	server.target, server.result = target.URL, make(chan agents.ClientFrame, 10)
	httpServer := httptest.NewServer(http.HandlerFunc(server.serve))
	t.Cleanup(httpServer.Close)

	cfg.Agent.ServerURL = httpServer.URL

	// Each worker registers its collector: one registry per run.
	registerer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()

	defer func() { prometheus.DefaultRegisterer = registerer }()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)

	go func() { done <- Run(ctx, cfg) }()

	var result agents.ClientFrame

	select {
	case result = <-server.result:
	case err := <-done:
		t.Fatalf("the agent stopped before its result: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("no result from the agent")
	}

	cancel()

	select {
	case <-done: //nolint:errcheck // how a canceled agent ends is not the subject
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return")
	}

	server.mu.Lock()
	defer server.mu.Unlock()

	return result, server.access, hit.Load()
}

func agentConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("SP_NODE_ROLE", config.NodeRoleAgent)
	t.Setenv("SP_AGENT_SELF_UPDATE", "false")

	cfg, err := config.Load()
	require.NoError(t, err)

	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Agent.Name = "acme-agent"
	cfg.Agent.KeysFile = filepath.Join(t.TempDir(), "keys.json")

	return cfg
}

// TestRunLANAccess: an agent that generates its keys reaches no local network
// whatever the server says, and stays so with the same keys, from the file or
// from SP_AGENT_KEYS; one with older keys keeps its access and warns (spec
// 2026-12-27-04).
func TestRunLANAccess(t *testing.T) {
	t.Chdir(t.TempDir())

	r := require.New(t)

	var logs syncBuffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	refused := func(cfg *config.Config) {
		result, access, hit := runOnce(t, cfg)
		r.False(hit, "the private target is never contacted")
		r.Equal(&agents.LANAccess{Mode: "list", Networks: []string{"public"}}, access)
		r.Contains(result.Output["error"], config.EnvAgentAllowedNetworks)
		r.NotContains(logs.String(), "Starting July 1, 2027")
	}

	fresh := agentConfig(t)
	fresh.Agent.EnrollmentToken = "spe_token"
	refused(fresh)

	identity, _, err := loadIdentity(fresh)
	r.NoError(err)
	r.True(identity.LANRestricted, "the marker is stored with the keys")

	raw, err := json.Marshal(identity)
	r.NoError(err)

	fromEnv := agentConfig(t)
	fromEnv.Agent.Keys = base64.StdEncoding.EncodeToString(raw)
	refused(fromEnv)

	// The same keys and a setting: the operator's choice.
	listed := agentConfig(t)
	listed.Agent.Keys = fromEnv.Agent.Keys
	listed.Agent.AllowedNetworks = []string{"127.0.0.0/8"}

	_, access, hit := runOnce(t, listed)
	r.True(hit)
	r.Equal(&agents.LANAccess{Mode: "list", Networks: []string{"127.0.0.0/8"}}, access)

	// Keys written before the marker existed.
	_, encoded := newTestIdentity(t)
	older := agentConfig(t)
	older.Agent.Keys = encoded

	_, access, hit = runOnce(t, older)
	r.True(hit)
	r.Equal(&agents.LANAccess{Mode: "default-all", Networks: []string{}}, access)
	r.Contains(logs.String(), "level=WARN msg=\"Starting July 1, 2027, you will need to explicitly allow this agent")
	r.Contains(logs.String(), config.EnvAgentAllowedNetworks)
}

// syncBuffer is a log sink the agent's goroutines share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(data)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func TestLogLANAccess(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	cfg := &config.Config{}
	cfg.Egress.AllowPrivateTargets = config.BoolPtr(true)
	cfg.Agent.AllowedNetworks = []string{"10.0.0.0/8"}

	var logs bytes.Buffer

	logLANAccess(t.Context(), cfg, bufferLogger(&logs))
	r.Contains(logs.String(), "level=WARN")
	r.Contains(logs.String(), "SP_AGENT_ALLOWED_NETWORKS wins for the networks")
	r.Contains(logs.String(), "host_resources=true")

	logs.Reset()

	cfg.Agent.AllowedNetworks = []string{"all"}
	logLANAccess(t.Context(), cfg, bufferLogger(&logs))
	r.Empty(logs.String())

	cfg.Egress.AllowPrivateTargets = config.BoolPtr(false)
	logLANAccess(t.Context(), cfg, bufferLogger(&logs))
	r.Contains(logs.String(), "SP_AGENT_ALLOWED_NETWORKS wins for the networks")
	r.Contains(logs.String(), "host_resources=false")
}

// An identity of an older agent has no marker once read.
func TestOlderKeysHaveNoLANMarker(t *testing.T) {
	t.Parallel()

	var identity backend.Identity

	require.NoError(t, json.Unmarshal([]byte(`{"agentUid":"a"}`), &identity))
	require.False(t, identity.LANRestricted)

	raw, err := json.Marshal(identity)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "lanRestricted")
}
