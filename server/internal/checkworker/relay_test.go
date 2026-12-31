package checkworker

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/integrations/relaytunnel"
	"github.com/fclairamb/solidping/server/internal/integrations/tunnel"
	"github.com/fclairamb/solidping/server/internal/relay"
	"github.com/fclairamb/solidping/server/internal/relay/relaytest"
)

const (
	relayCheckType  = checkerdef.CheckType("test-relayed")
	relayMonitorUID = "monitor-of-home"
)

// relayHome is a private location with one agent, that a check can go through.
type relayHome struct {
	agent *models.Agent
	hub   *relay.Hub
}

func (h *relayHome) GetCheck(_ context.Context, orgUID, checkUID string) (*models.Check, error) {
	if checkUID != relayMonitorUID {
		return nil, errNoSuchCheck
	}

	return &models.Check{
		UID: checkUID, OrganizationUID: orgUID, Type: string(checkerdef.CheckTypePrivateLocation),
		Config: models.JSONMap{"region": "@home"},
	}, nil
}

func (h *relayHome) ListActiveAgentsByRegion(_ context.Context, _, region string) ([]*models.Agent, error) {
	if region != "@home" {
		return nil, nil
	}

	return []*models.Agent{h.agent}, nil
}

func newRelayHome(allowed ...string) *relayHome {
	agent := models.NewAgent("", "@home", "Garage", "", "", "")
	agent.Description = &models.AgentDescription{
		Capabilities: []string{models.CapabilityRelay}, Relay: &models.AgentRelay{Allow: allowed},
	}

	return &relayHome{agent: agent, hub: relay.NewHub()}
}

func (h *relayHome) resolver() tunnel.Resolver {
	return tunnel.NewRelayResolver(h, nil, nil, &relaytunnel.Router{Agents: h, Hub: h.hub})
}

// greetedChecker is up when the target says something.
type greetedChecker struct {
	addr string
	// connected is called once the connection is open.
	connected func()
}

func (c *greetedChecker) Type() checkerdef.CheckType { return relayCheckType }

func (c *greetedChecker) Validate(*checkerdef.CheckSpec) error { return nil }

func (c *greetedChecker) Execute(ctx context.Context, _ checkerdef.Config) (*checkerdef.Result, error) {
	down := func(err error) *checkerdef.Result {
		return &checkerdef.Result{Status: checkerdef.StatusDown, Output: map[string]any{"error": err.Error()}}
	}

	dialer := checkerdef.TunnelDialerFrom(ctx)
	if dialer == nil {
		return down(errors.ErrUnsupported), nil
	}

	conn, err := dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return down(err), nil
	}

	defer func() { _ = conn.Close() }()

	if c.connected != nil {
		c.connected()
	}

	if _, err = io.ReadFull(conn, make([]byte, 1)); err != nil {
		return down(err), nil
	}

	return &checkerdef.Result{Status: checkerdef.StatusUp}, nil
}

// relayTarget accepts connections, and greets when asked to.
func relayTarget(t *testing.T, greets bool) string {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			if greets {
				_, _ = conn.Write([]byte("hello"))
			}
		}
	}()

	return listener.Addr().String()
}

func relayedJob(
	t *testing.T, home *relayHome, checker *greetedChecker,
) (*CheckWorker, *sqlite.Service, *models.CheckJob, context.Context) {
	t.Helper()

	runner, dbSvc, ctx := setupTestRunner(t)
	t.Cleanup(func() { _ = dbSvc.Close() })

	runner.getChecker, runner.parseConfig = stubResolvers(relayCheckType, checker)
	ctx = tunnel.WithResolver(ctx, home.resolver())

	return runner, dbSvc, setupTunnelJob(t, runner, dbSvc, ctx, relayCheckType, models.JSONMap{
		checkerdef.TunnelCheckUIDConfigKey: relayMonitorUID,
	}), ctx
}

func resultCount(t *testing.T, dbSvc *sqlite.Service, job *models.CheckJob) int {
	t.Helper()

	count, err := dbSvc.DB().NewSelect().Model((*models.Result)(nil)).
		Where("check_uid = ? AND worker_uid IS NOT NULL", job.CheckUID).Count(t.Context())
	require.NoError(t, err)

	return count
}

//nolint:paralleltest // Test uses shared database state
func TestExecuteJob_ThroughPrivateLocation(t *testing.T) {
	r := require.New(t)
	target := relayTarget(t, true)
	home := newRelayHome(target)
	runner, dbSvc, job, ctx := relayedJob(t, home, &greetedChecker{addr: target})
	relaytest.Connect(t, home.hub, job.OrganizationUID, home.agent.UID, target)

	r.NoError(runner.executeJob(ctx, runner.logger, job))

	result := lastResultForJob(t, dbSvc, ctx, job)
	r.Equal(int(checkerdef.StatusUp), *result.Status)
	r.InDelta(relaytest.ConnectTime.Milliseconds(), result.Metrics[checkerdef.MetricKeyRelayConnectMs], 0.1)
	r.Contains(result.Metrics, checkerdef.MetricKeyRelayRoundTripMs)
	r.Contains(result.Metrics, checkerdef.MetricKeyTunnelSetupMs)
	r.Equal("Garage", result.Output[checkerdef.OutputKeyRelayAgent])
}

// An address that is not on the agent's list is a failure of the tunnel, not
// of the target.
//
//nolint:paralleltest // Test uses shared database state
func TestExecuteJob_PrivateLocationRefusesTheAddress(t *testing.T) {
	r := require.New(t)
	target := relayTarget(t, true)
	home := newRelayHome("10.0.0.1:22")
	runner, dbSvc, job, ctx := relayedJob(t, home, &greetedChecker{addr: target})
	relaytest.Connect(t, home.hub, job.OrganizationUID, home.agent.UID, "10.0.0.1:22")

	r.NoError(runner.executeJob(ctx, runner.logger, job))

	result := lastResultForJob(t, dbSvc, ctx, job)
	r.Equal(int(checkerdef.StatusError), *result.Status)
	r.Equal(true, result.Output[checkerdef.OutputKeyTunnelFailed])
	r.Contains(result.Output[checkerdef.OutputKeyError], target)
}

// A location that is offline, before or during the check, says nothing about
// the target: no result, and the check runs again soon.
//
//nolint:paralleltest // Test uses shared database state
func TestExecuteJob_OfflinePrivateLocationGivesNoResult(t *testing.T) {
	target := relayTarget(t, false)

	for _, during := range []bool{false, true} {
		r := require.New(t)
		home := newRelayHome(target)
		checker := &greetedChecker{addr: target}
		runner, dbSvc, job, ctx := relayedJob(t, home, checker)

		if during {
			checker.connected = relaytest.Connect(t, home.hub, job.OrganizationUID, home.agent.UID, target)
		}

		r.NoError(runner.executeJob(ctx, runner.logger, job))
		r.Zero(resultCount(t, dbSvc, job), "during=%v", during)

		released := new(models.CheckJob)
		r.NoError(dbSvc.DB().NewSelect().Model(released).Where("uid = ?", job.UID).Scan(ctx))
		r.Nil(released.LeaseWorkerUID)
		r.NotNil(released.ScheduledAt)
		r.WithinRange(*released.ScheduledAt, time.Now(), time.Now().Add(noResultRetryDelay))
	}
}
