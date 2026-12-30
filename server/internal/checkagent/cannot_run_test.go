package checkagent_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errNoDatabase = errors.New("no database")

type brokenWorkers struct{}

func (brokenWorkers) GetWorkerBySlug(context.Context, string) (*models.Worker, error) {
	return nil, errNoDatabase
}

func described(types ...string) *models.AgentDescription {
	return &models.AgentDescription{CheckTypes: types, Capabilities: []string{"ipv4"}}
}

// One case per reason, in the order they are given.
func TestWhyNotRun(t *testing.T) {
	t.Parallel()

	now := time.Now()
	sealed := "not an envelope"
	online := func() *models.Agent {
		return &models.Agent{Status: models.AgentStatusActive, LastSeenAt: &now, SealingPublicKey: "age1x"}
	}
	with := func(change func(*models.Agent)) *models.Agent {
		agent := online()
		change(agent)

		return agent
	}
	// Every capability reason at once: a status reason still comes first.
	unable := &checkagent.Subject{
		CheckType: "ssh", Capabilities: []string{models.CheckTypeCapability("docker")}, Described: true, Sealed: &sealed,
	}

	cases := map[string]struct {
		agent   *models.Agent
		subject *checkagent.Subject
		want    checkagent.Reason
	}{
		"no row":  {subject: unable, want: checkagent.ReasonDeleted},
		"deleted": {agent: with(deleted), subject: unable, want: checkagent.ReasonDeleted},
		"revoked": {agent: with(revoked), subject: unable, want: checkagent.ReasonRevoked},
		"offline": {agent: with(offline), subject: unable, want: checkagent.ReasonOffline},
		"type":    {agent: online(), subject: unable, want: checkagent.ReasonCannotRunType},
		"icmp": {
			agent: online(),
			subject: &checkagent.Subject{
				CheckType: "icmp", Capabilities: []string{models.CheckTypeCapability("icmp")}, Described: true, Sealed: &sealed,
			},
			want: checkagent.ReasonNoICMP,
		},
		"secrets": {
			agent: online(),
			subject: &checkagent.Subject{
				CheckType: "ssh", Capabilities: []string{models.CheckTypeCapability("ssh")}, Described: true, Sealed: &sealed,
			},
			want: checkagent.ReasonCannotReadSecrets,
		},
		"able": {
			agent: online(),
			subject: &checkagent.Subject{
				CheckType: "ssh", Capabilities: []string{models.CheckTypeCapability("ssh")}, Described: true,
			},
		},
		"never reported": {agent: online(), subject: &checkagent.Subject{CheckType: "icmp"}},
	}

	for name, tt := range cases {
		require.Equal(t, tt.want, checkagent.WhyNotRun(tt.agent, now, tt.subject), name)
	}

	require.Equal(t,
		[]checkagent.Reason{checkagent.ReasonCannotRunType, checkagent.ReasonCannotReadSecrets},
		checkagent.CapabilityReasons(online(), unable))
}

func TestCapabilities(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	w := newWorld(t)

	silent := w.agent("silent", "@office", nil)
	set, isDescribed, err := checkagent.Capabilities(ctx, w.db, silent)
	r.NoError(err)
	r.Nil(set)
	r.False(isDescribed)

	legacy := w.agent("legacy", "@office", nil)
	worker := models.NewWorker(agents.WorkerSlug(legacy.UID), "legacy")
	worker.Capabilities = []string{"ipv4"}
	_, err = w.db.DB().NewInsert().Model(worker).Exec(ctx)
	r.NoError(err)
	set, isDescribed, err = checkagent.Capabilities(ctx, w.db, legacy)
	r.NoError(err)
	r.Equal([]string{"ipv4"}, set)
	r.False(isDescribed)

	set, isDescribed, err = checkagent.Capabilities(ctx, brokenWorkers{},
		&models.Agent{Description: described("docker")})
	r.NoError(err)
	r.Contains(set, "ipv4")
	r.True(isDescribed)

	_, _, err = checkagent.Capabilities(ctx, brokenWorkers{}, silent)
	r.ErrorIs(err, errNoDatabase)

	found, err := checkagent.LoadAcrossOrgs(ctx, w.db.DB(), []string{silent.UID, uuid.NewString()})
	r.NoError(err)
	r.Len(found, 1)

	empty, err := checkagent.LoadAcrossOrgs(ctx, w.db.DB(), nil)
	r.NoError(err)
	r.Empty(empty)

	r.NoError(w.db.Close())
	_, err = checkagent.LoadAcrossOrgs(ctx, w.db.DB(), []string{silent.UID})
	r.Error(err)
}
