package agentws_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errReadFailed = errors.New("dial tcp: i/o timeout")

// unreadDB fails the reads of checks and of check jobs once down is set.
type unreadDB struct {
	db.Service

	down atomic.Bool
}

func (d *unreadDB) GetCheck(ctx context.Context, orgUID, checkUID string) (*models.Check, error) {
	if d.down.Load() {
		return nil, errReadFailed
	}

	return d.Service.GetCheck(ctx, orgUID, checkUID)
}

func (d *unreadDB) GetCheckJobByUID(ctx context.Context, uid string) (*models.CheckJob, error) {
	if d.down.Load() {
		return nil, errReadFailed
	}

	return d.Service.GetCheckJobByUID(ctx, uid)
}

func newUnreadEnv(t *testing.T) (*env, *unreadDB) {
	t.Helper()

	database := &unreadDB{}
	e := newEnvWrapped(t, nil, nil, func(inner db.Service) db.Service {
		database.Service = inner

		return database
	})

	return e, database
}

// TestResultWithFailedJobLookupIsInternalError: a job that could not be read is
// not a job outside the agent's scope.
func TestResultWithFailedJobLookupIsInternalError(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e, database := newUnreadEnv(t)

	e.createCheck("web", []string{testRegion})
	conn, _, _ := e.enroll(e.mintToken(), "dc1-agent")

	jobs := roundTrip(t, conn, agentcrypto.ClientFrame{Type: agentcrypto.MsgTypeClaim, ID: "c1", MaxJobs: 5}).Jobs
	r.Len(jobs, 1)

	database.down.Store(true)

	resp := roundTrip(t, conn, agentcrypto.ClientFrame{
		Type: agentcrypto.MsgTypeResult, ID: "r1", JobUID: jobs[0].UID, LeaseToken: *jobs[0].LeaseToken,
		Status: int(models.ResultStatusUp),
	})
	r.Equal(agentcrypto.MsgTypeError, resp.Type)
	r.Equal("INTERNAL_ERROR", resp.Code)
	r.Equal("job lookup failed", resp.Title)
}

// TestTunnelJobReleasedWhenBastionUnread: a tunnel check that could not be read
// is not a deleted one. The job is released without a result and runs again soon.
func TestTunnelJobReleasedWhenBastionUnread(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	e, database := newUnreadEnv(t)

	conn, keys, _ := e.enroll(e.mintToken(), "dc1-agent")
	ssh := e.createSSHTunnelCheck("bastion", []string{testRegion}, keys.X25519Recipient)
	dep := e.createTunneledDependent("private-api", []string{testRegion}, ssh.UID)

	database.down.Store(true)

	resp := roundTrip(t, conn, agentcrypto.ClientFrame{Type: agentcrypto.MsgTypeClaim, ID: "c1", MaxJobs: 10})
	r.Equal(agentcrypto.MsgTypeJobs, resp.Type)

	_, dispatched := findJob(resp.Jobs, dep.UID)
	r.False(dispatched)

	count, err := e.dbSvc.DB().NewSelect().Model((*models.Result)(nil)).
		Where("check_uid = ? AND worker_uid IS NOT NULL", dep.UID).Count(t.Context())
	r.NoError(err)
	r.Zero(count)

	job := e.jobFor(dep.UID)
	r.Nil(job.LeaseWorkerUID)
	r.NotNil(job.ScheduledAt)
	r.WithinRange(*job.ScheduledAt, time.Now(), time.Now().Add(time.Minute))
}
