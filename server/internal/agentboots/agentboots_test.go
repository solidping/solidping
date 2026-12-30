package agentboots_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agentboots"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
)

func TestFindShared(t *testing.T) {
	t.Parallel()

	const (
		window  = 5 * time.Minute
		overlap = 2 * time.Minute
	)

	now := time.Now()
	// boot was first seen `first` ago and last seen `last` ago.
	boot := func(id string, first, last time.Duration) models.AgentBoot {
		return models.AgentBoot{BootID: id, FirstSeenAt: now.Add(-first), LastSeenAt: now.Add(-last)}
	}

	tests := []struct {
		name         string
		boots        []models.AgentBoot
		since        time.Duration
		older, newer string
	}{
		{name: "none"},
		{name: "one process", boots: []models.AgentBoot{boot("a", time.Hour, 0)}},
		{name: "restart", boots: []models.AgentBoot{boot("a", time.Hour, 4*time.Minute), boot("b", 3*time.Minute, 0)}},
		{name: "short overlap", boots: []models.AgentBoot{
			boot("a", time.Hour, 2*time.Minute), boot("b", 3*time.Minute, 0),
		}},
		{
			name:  "side by side, exactly the threshold",
			boots: []models.AgentBoot{boot("b", 3*time.Minute, 0), boot("a", time.Hour, time.Minute)},
			since: 3 * time.Minute, older: "a", newer: "b",
		},
		{name: "the older one is gone", boots: []models.AgentBoot{
			boot("a", time.Hour, window), boot("b", 30*time.Minute, 0),
		}},
		{name: "the newer one is gone", boots: []models.AgentBoot{
			boot("a", time.Hour, 0), boot("b", 30*time.Minute, window),
		}},
		{
			name: "three processes: since the second one",
			boots: []models.AgentBoot{
				boot("c", 10*time.Minute, 0), boot("a", time.Hour, 0), boot("b", 20*time.Minute, 0),
			},
			since: 20 * time.Minute, older: "a", newer: "b",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			shared := agentboots.FindShared(tt.boots, window, overlap, now)
			if tt.older == "" {
				require.Nil(t, shared)

				return
			}

			require.NotNil(t, shared)
			require.Equal(t, agentboots.Shared{
				Since: now.Add(-tt.since), OlderBootID: tt.older, NewerBootID: tt.newer,
			}, *shared)
		})
	}
}

func TestBootsLifecycle(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	svc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(svc.Initialize(ctx))
	t.Cleanup(func() { _ = svc.Close() })

	bunDB := svc.DB()
	agent := models.NewSystemAgent("eu-west-1", "machine", "ed-1", "x-1", "fp-1")
	_, err = bunDB.NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	get := func() models.AgentBoot {
		boots, listErr := agentboots.List(ctx, bunDB, agent.UID)
		r.NoError(listErr)
		r.Len(boots[agent.UID], 1)

		return boots[agent.UID][0]
	}

	r.NoError(agentboots.Connect(ctx, bunDB, agent.UID, "boot-1", "conn-1"))
	first := get()
	r.Equal("conn-1", *first.ConnID)

	time.Sleep(2 * time.Millisecond)
	r.NoError(agentboots.Touch(ctx, bunDB, agent.UID, "boot-1"))
	touched := get()
	r.True(touched.LastSeenAt.After(first.LastSeenAt))
	r.True(touched.FirstSeenAt.Equal(first.FirstSeenAt))

	// The process reconnected before its old connection was torn down.
	r.NoError(agentboots.Connect(ctx, bunDB, agent.UID, "boot-1", "conn-2"))
	r.True(get().FirstSeenAt.Equal(first.FirstSeenAt), "a reconnect keeps the first sighting")
	r.NoError(agentboots.Disconnect(ctx, bunDB, agent.UID, "boot-1", "conn-1"))
	r.Equal("conn-2", *get().ConnID)
	r.NoError(agentboots.Disconnect(ctx, bunDB, agent.UID, "boot-1", "conn-2"))
	r.Nil(get().ConnID)

	none, err := agentboots.List(ctx, bunDB)
	r.NoError(err)
	r.Empty(none)

	pruned, err := agentboots.Prune(ctx, bunDB, time.Now().Add(-time.Minute))
	r.NoError(err)
	r.Zero(pruned)
	pruned, err = agentboots.Prune(ctx, bunDB, time.Now().Add(time.Minute))
	r.NoError(err)
	r.EqualValues(1, pruned)

	_, err = bunDB.NewDropTable().Model((*models.AgentBoot)(nil)).Exec(ctx)
	r.NoError(err)
	r.Error(agentboots.Connect(ctx, bunDB, agent.UID, "boot-1", ""))
	r.Error(agentboots.Touch(ctx, bunDB, agent.UID, "boot-1"))
	r.Error(agentboots.Disconnect(ctx, bunDB, agent.UID, "boot-1", "conn-1"))
	_, err = agentboots.List(ctx, bunDB, agent.UID)
	r.Error(err)
	_, err = agentboots.Prune(ctx, bunDB, time.Now())
	r.Error(err)
}
