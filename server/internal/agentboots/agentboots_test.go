package agentboots_test

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/agentboots"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/postgres"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/regions"
	"github.com/fclairamb/solidping/server/internal/testsupport"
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

// comparePairs is the reference for FindShared: every pair of processes, and
// the one whose newer process was first seen first.
func comparePairs(boots []models.AgentBoot, window, overlap time.Duration, now time.Time) *agentboots.Shared {
	var found *agentboots.Shared

	liveAfter := now.Add(-window)

	for i := range boots {
		for j := range boots {
			older, newer := &boots[i], &boots[j]
			if i == j || !older.LastSeenAt.After(liveAfter) || !newer.LastSeenAt.After(liveAfter) ||
				newer.FirstSeenAt.Before(older.FirstSeenAt) ||
				older.LastSeenAt.Before(newer.FirstSeenAt.Add(overlap)) {
				continue
			}

			if found == nil || newer.FirstSeenAt.Before(found.Since) {
				found = &agentboots.Shared{Since: newer.FirstSeenAt, OlderBootID: older.BootID, NewerBootID: newer.BootID}
			}
		}
	}

	return found
}

// TestFindSharedMatchesEveryPair: one pass finds what comparing every pair does.
func TestFindSharedMatchesEveryPair(t *testing.T) {
	t.Parallel()

	const (
		window  = 10 * time.Minute
		overlap = 3 * time.Minute
	)

	now := time.Now()
	rnd := rand.New(rand.NewPCG(1, 2))
	found := 0

	for range 20_000 {
		firsts := map[time.Time]bool{}
		boots := make([]models.AgentBoot, rnd.IntN(6))

		for i := range boots {
			first := rnd.IntN(20)
			boots[i] = models.AgentBoot{
				BootID:      strconv.Itoa(i),
				FirstSeenAt: now.Add(-time.Duration(first) * time.Minute),
				LastSeenAt:  now.Add(-time.Duration(rnd.IntN(first+1)) * time.Minute),
			}
			firsts[boots[i].FirstSeenAt] = true
		}

		want := comparePairs(boots, window, overlap, now)
		got := agentboots.FindShared(boots, window, overlap, now)

		if want == nil {
			require.Nil(t, got, "%+v", boots)

			continue
		}

		found++

		require.NotNil(t, got, "%+v", boots)
		require.Equal(t, want.Since, got.Since, "%+v", boots)

		// Several pairs can only answer when processes appeared together.
		if len(firsts) == len(boots) {
			require.Equal(t, want, got, "%+v", boots)
		}
	}

	require.Greater(t, found, 1000)
}

// onEachDatabase runs a test on SQLite and on PostgreSQL.
func onEachDatabase(t *testing.T, run func(t *testing.T, bunDB *bun.DB)) {
	t.Helper()

	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()

		svc, err := sqlite.New(t.Context(), sqlite.Config{InMemory: true})
		require.NoError(t, err)
		t.Cleanup(func() { _ = svc.Close() })
		require.NoError(t, svc.Initialize(t.Context()))

		run(t, svc.DB())
	})

	t.Run("postgres", func(t *testing.T) {
		t.Parallel()

		if testing.Short() {
			t.Skip("skipping embedded-postgres test in -short mode")
		}

		svc, err := postgres.New(t.Context(), &postgres.Config{
			Embedded: true, Port: testsupport.FreePort(t), RunMode: "test",
		})
		if err != nil {
			testsupport.PostgresUnavailable(t, err)
		}

		t.Cleanup(func() { _ = svc.Close() })

		if initErr := svc.Initialize(t.Context()); initErr != nil {
			testsupport.PostgresInitFailed(t, initErr)
		}

		run(t, svc.DB())
	})
}

func newAgent(t *testing.T, bunDB *bun.DB, name string) string {
	t.Helper()

	agent := models.NewSystemAgent("eu-west-1", name, "ed-"+name, "x-"+name, "fp-"+name)
	_, err := bunDB.NewInsert().Model(agent).Exec(t.Context())
	require.NoError(t, err)

	return agent.UID
}

// insertBoots writes n processes of an agent as they were before MaxPerAgent:
// "<prefix>0" is the one seen last.
func insertBoots(t *testing.T, bunDB *bun.DB, agentUID, prefix string, n int, seen time.Time) {
	t.Helper()

	rows := make([]models.AgentBoot, n)
	for i := range rows {
		at := seen.Add(-time.Duration(i) * time.Second).UTC()
		rows[i] = models.AgentBoot{
			AgentUID: agentUID, BootID: prefix + strconv.Itoa(i), FirstSeenAt: at, LastSeenAt: at,
		}
	}

	_, err := bunDB.NewInsert().Model(&rows).Exec(t.Context())
	require.NoError(t, err)
}

func storedBoots(t *testing.T, bunDB *bun.DB, agentUID string) []string {
	t.Helper()

	var ids []string
	require.NoError(t, bunDB.NewSelect().Model((*models.AgentBoot)(nil)).
		Column("boot_id").Where("agent_uid = ?", agentUID).OrderExpr("last_seen_at DESC").Scan(t.Context(), &ids))

	return ids
}

// TestConnectForgetsTheOldestProcesses: an agent that keeps sending new boot
// IDs has MaxPerAgent rows, the ones seen last, and those of another agent stay.
func TestConnectForgetsTheOldestProcesses(t *testing.T) {
	t.Parallel()
	onEachDatabase(t, func(t *testing.T, bunDB *bun.DB) {
		t.Helper()
		r := require.New(t)
		agentUID, other := newAgent(t, bunDB, "flood"), newAgent(t, bunDB, "other")

		// More than the cap already: the next connection cleans up.
		insertBoots(t, bunDB, agentUID, "old-", 100, time.Now().Add(-time.Hour))
		insertBoots(t, bunDB, other, "other-", 5, time.Now().Add(-2*time.Hour))
		r.NoError(agentboots.Connect(t.Context(), bunDB, agentUID, "boot-0", ""))

		stored := storedBoots(t, bunDB, agentUID)
		r.Len(stored, agentboots.MaxPerAgent)
		r.Equal([]string{"boot-0", "old-0", "old-1"}, stored[:3])

		for i := 1; i <= 2*agentboots.MaxPerAgent; i++ {
			bootID := fmt.Sprintf("boot-%d", i)
			r.NoError(agentboots.Connect(t.Context(), bunDB, agentUID, bootID, ""))

			stored = storedBoots(t, bunDB, agentUID)
			r.Len(stored, agentboots.MaxPerAgent)
			r.Contains(stored, bootID)
			time.Sleep(time.Millisecond) // distinct timestamps
		}

		r.NotContains(stored, "old-0")
		r.Contains(stored, fmt.Sprintf("boot-%d", agentboots.MaxPerAgent+1))
		r.Len(storedBoots(t, bunDB, other), 5)

		known, err := agentboots.Known(t.Context(), bunDB, agentUID, stored[0])
		r.NoError(err)
		r.True(known)
		known, err = agentboots.Known(t.Context(), bunDB, other, stored[0])
		r.NoError(err)
		r.False(known, "a boot ID is known for its own agent only")
	})
}

// TestConnectKeepsLiveProcesses: a flood of new processes, connected or not,
// pushes out neither the row of an established live process nor the new row.
// An open connection nobody was heard on for longer than any liveness window
// protects nothing.
func TestConnectKeepsLiveProcesses(t *testing.T) {
	t.Parallel()
	onEachDatabase(t, func(t *testing.T, bunDB *bun.DB) {
		t.Helper()
		r := require.New(t)
		ctx := t.Context()

		for _, connID := range []string{"", "conn"} {
			agentUID := newAgent(t, bunDB, "agent-"+connID)

			r.NoError(agentboots.Connect(ctx, bunDB, agentUID, "live", "conn-live"))
			r.NoError(agentboots.Connect(ctx, bunDB, agentUID, "ghost", "conn-ghost"))
			// The live one uses the longest idle window, and is almost at its end.
			for bootID, silent := range map[string]time.Duration{
				"live":  regions.MaxLivenessWindow - time.Minute,
				"ghost": regions.MaxLivenessWindow + time.Minute,
			} {
				at := time.Now().Add(-silent).UTC()
				_, err := bunDB.NewUpdate().Model((*models.AgentBoot)(nil)).
					Set("first_seen_at = ?", at).Set("last_seen_at = ?", at).
					Where("agent_uid = ?", agentUID).Where("boot_id = ?", bootID).Exec(ctx)
				r.NoError(err)
			}

			for i := range 2 * agentboots.MaxPerAgent {
				bootID := fmt.Sprintf("flood-%d", i)
				r.NoError(agentboots.Connect(ctx, bunDB, agentUID, bootID, connID))
				r.Contains(storedBoots(t, bunDB, agentUID), bootID, "never the row just written")
				time.Sleep(time.Millisecond)
			}

			stored := storedBoots(t, bunDB, agentUID)
			r.Len(stored, agentboots.MaxPerAgent)
			r.Contains(stored, "live")
			r.NotContains(stored, "ghost")
		}
	})
}

// TestListIsBounded: rows written before the cap are not loaded either.
func TestListIsBounded(t *testing.T) {
	t.Parallel()
	onEachDatabase(t, func(t *testing.T, bunDB *bun.DB) {
		t.Helper()
		r := require.New(t)
		one, two, none := newAgent(t, bunDB, "one"), newAgent(t, bunDB, "two"), newAgent(t, bunDB, "none")

		insertBoots(t, bunDB, one, "one-", 3*agentboots.MaxPerAgent, time.Now())
		insertBoots(t, bunDB, two, "two-", 3, time.Now().Add(-24*time.Hour))

		boots, err := agentboots.List(t.Context(), bunDB, one, two, none)
		r.NoError(err)
		r.Len(boots, 2)
		r.Len(boots[one], agentboots.MaxPerAgent)
		r.Len(boots[two], 3)

		for agentUID, prefix := range map[string]string{one: "one-", two: "two-"} {
			for i, boot := range boots[agentUID] {
				r.Equal(agentUID, boot.AgentUID)
				r.Equal(prefix+strconv.Itoa(i), boot.BootID, "seen last first")
				r.False(boot.FirstSeenAt.IsZero())
			}
		}
	})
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

	r.NoError(agentboots.Connect(ctx, bunDB, agent.UID, "boot-1", ""))
	insertBoots(t, bunDB, agent.UID, "old-", agentboots.MaxPerAgent, time.Now().Add(-time.Hour))
	_, err = bunDB.ExecContext(ctx, `CREATE TRIGGER keep_boots BEFORE DELETE ON agent_boots
		BEGIN SELECT RAISE(ABORT, 'kept'); END`)
	r.NoError(err)
	r.ErrorContains(agentboots.Connect(ctx, bunDB, agent.UID, "boot-2", ""), "failed to forget")

	_, err = bunDB.NewDropTable().Model((*models.AgentBoot)(nil)).Exec(ctx)
	r.NoError(err)
	r.Error(agentboots.Connect(ctx, bunDB, agent.UID, "boot-1", ""))
	_, err = agentboots.Known(ctx, bunDB, agent.UID, "boot-1")
	r.Error(err)
	r.Error(agentboots.Touch(ctx, bunDB, agent.UID, "boot-1"))
	r.Error(agentboots.Disconnect(ctx, bunDB, agent.UID, "boot-1", "conn-1"))
	_, err = agentboots.List(ctx, bunDB, agent.UID)
	r.Error(err)
	_, err = agentboots.Prune(ctx, bunDB, time.Now())
	r.Error(err)
}
