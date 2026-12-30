// Package agentboots records the processes ("boots") seen under each agent's
// identity (spec 2026-12-30-01). It is what tells an agent that restarted from
// two live processes that share the same keys.
//
// Every timestamp is written with the database's clock, never a replica's, so
// that rows written through different server replicas compare.
package agentboots

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/schema"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

const (
	// SharedOverlap is how long two processes must be seen side by side before
	// the identity counts as shared. A rolling update or a restart overlaps for
	// less.
	SharedOverlap = 2 * time.Minute
	// Retention is how long a process is remembered after it was last seen.
	Retention = 7 * 24 * time.Hour
	// MaxPerAgent is how many processes are remembered per agent. The agent
	// chooses its boot IDs, so nothing else bounds them.
	MaxPerAgent = 20
	// liveWindow is how long a process with an open connection may stay silent
	// and still keep its row: regions.MaxLivenessWindow, the longest any agent
	// can have (package regions imports this one).
	liveWindow = 5 * agents.MaxMaxIdle
)

// Now returns an SQL expression for the database's current time. SQLite runs
// inside this process, so its clock is this process's: the time is bound, in
// the format bun gives every other timestamp.
func Now(idb bun.IDB) schema.QueryAppender {
	if idb.Dialect().Name() == dialect.PG {
		// Not now(), which is the start of the transaction.
		return bun.SafeQuery("clock_timestamp()")
	}

	return bun.SafeQuery("?", time.Now().UTC())
}

// Connect records that a process connected, and forgets the processes of the
// agent beyond MaxPerAgent. An empty connID leaves the stored connection alone.
// The caller's transaction makes the two one step.
func Connect(ctx context.Context, idb bun.IDB, agentUID, bootID, connID string) error {
	now := Now(idb)

	row := &models.AgentBoot{AgentUID: agentUID, BootID: bootID}
	if connID != "" {
		row.ConnID = &connID
	}

	if _, err := idb.NewInsert().Model(row).
		Value("first_seen_at", "?", now).
		Value("last_seen_at", "?", now).
		On("CONFLICT (agent_uid, boot_id) DO UPDATE").
		Set("last_seen_at = EXCLUDED.last_seen_at").
		Set("conn_id = COALESCE(EXCLUDED.conn_id, boot.conn_id)").
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record the agent process: %w", err)
	}

	return forgetExcess(ctx, idb, agentUID, bootID)
}

// forgetExcess deletes the processes of an agent beyond MaxPerAgent, never
// bootID. It keeps the live ones first, the longest-running before the others: a
// flood of new processes, even connected ones, cannot push out an established
// process, whose leases would then be freed as those of a silent one.
func forgetExcess(ctx context.Context, idb bun.IDB, agentUID, bootID string) error {
	const live = "conn_id IS NOT NULL AND last_seen_at > ?"

	liveAfter := bun.SafeQuery("?", time.Now().Add(-liveWindow).UTC())
	if idb.Dialect().Name() == dialect.PG {
		liveAfter = bun.SafeQuery("clock_timestamp() - ? * interval '1 second'", int(liveWindow.Seconds()))
	}

	kept := idb.NewSelect().Model((*models.AgentBoot)(nil)).
		Column("boot_id").
		Where("agent_uid = ?", agentUID).
		Where("boot_id <> ?", bootID).
		OrderExpr("CASE WHEN "+live+" THEN 0 ELSE 1 END", liveAfter).
		OrderExpr("CASE WHEN "+live+" THEN first_seen_at END", liveAfter).
		OrderExpr("last_seen_at DESC").
		Limit(MaxPerAgent - 1)

	if _, err := idb.NewDelete().Model((*models.AgentBoot)(nil)).
		Where("agent_uid = ?", agentUID).
		Where("boot_id <> ?", bootID).
		Where("boot_id NOT IN (?)", kept).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to forget the oldest agent processes: %w", err)
	}

	return nil
}

// Known reports whether a process of the agent is already recorded.
func Known(ctx context.Context, idb bun.IDB, agentUID, bootID string) (bool, error) {
	known, err := idb.NewSelect().Model((*models.AgentBoot)(nil)).
		Where("agent_uid = ?", agentUID).
		Where("boot_id = ?", bootID).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to look up the agent process: %w", err)
	}

	return known, nil
}

// Touch records that a process was just heard from.
func Touch(ctx context.Context, idb bun.IDB, agentUID, bootID string) error {
	if _, err := idb.NewUpdate().Model((*models.AgentBoot)(nil)).
		Set("last_seen_at = ?", Now(idb)).
		Where("agent_uid = ?", agentUID).
		Where("boot_id = ?", bootID).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to refresh the agent process: %w", err)
	}

	return nil
}

// Disconnect records that connection connID of a process closed. A process that
// already reconnected keeps its newer connection.
func Disconnect(ctx context.Context, idb bun.IDB, agentUID, bootID, connID string) error {
	if _, err := idb.NewUpdate().Model((*models.AgentBoot)(nil)).
		Set("conn_id = NULL").
		Where("agent_uid = ?", agentUID).
		Where("boot_id = ?", bootID).
		Where("conn_id = ?", connID).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to close the agent process connection: %w", err)
	}

	return nil
}

// List returns the known processes of the given agents, by agent UID: at most
// MaxPerAgent each, the ones seen last first.
func List(ctx context.Context, idb bun.IDB, agentUIDs ...string) (map[string][]models.AgentBoot, error) {
	if len(agentUIDs) == 0 {
		return map[string][]models.AgentBoot{}, nil
	}

	ranked := idb.NewSelect().Model((*models.AgentBoot)(nil)).
		ColumnExpr("boot.*").
		ColumnExpr("row_number() OVER (PARTITION BY agent_uid ORDER BY last_seen_at DESC, boot_id) AS seen_rank").
		Where("agent_uid IN (?)", bun.List(agentUIDs))

	var rows []models.AgentBoot
	if err := idb.NewSelect().Model(&rows).
		ModelTableExpr("(?) AS boot", ranked).
		Where("seen_rank <= ?", MaxPerAgent).
		OrderExpr("agent_uid, seen_rank").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("failed to list agent processes: %w", err)
	}

	byAgent := make(map[string][]models.AgentBoot, len(agentUIDs))
	for i := range rows {
		byAgent[rows[i].AgentUID] = append(byAgent[rows[i].AgentUID], rows[i])
	}

	return byAgent, nil
}

// Prune forgets the processes last seen before cutoff, and returns how many.
func Prune(ctx context.Context, idb bun.IDB, cutoff time.Time) (int64, error) {
	res, err := idb.NewDelete().Model((*models.AgentBoot)(nil)).
		Where("last_seen_at < ?", cutoff.UTC()).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to prune agent processes: %w", err)
	}

	pruned, _ := res.RowsAffected()

	return pruned, nil
}

// Shared names two live processes of one agent that were seen side by side.
type Shared struct {
	// Since is when the second of the two was first seen.
	Since time.Time
	// OlderBootID and NewerBootID are the two processes.
	OlderBootID string
	NewerBootID string
}

// FindShared returns the longest-running pair of processes that share the
// identity of an agent, nil when there is none: both seen within window
// (regions.LivenessWindow), and the older one still seen at least overlap after
// the newer one appeared. The state clears by itself once one of the two stops
// being seen.
func FindShared(boots []models.AgentBoot, window, overlap time.Duration, now time.Time) *Shared {
	liveAfter := now.Add(-window)
	live := make([]*models.AgentBoot, 0, len(boots))

	for i := range boots {
		if boots[i].LastSeenAt.After(liveAfter) {
			live = append(live, &boots[i])
		}
	}

	// First seen first; of those first seen together, the one seen last first.
	slices.SortStableFunc(live, func(a, b *models.AgentBoot) int {
		return cmp.Or(a.FirstSeenAt.Compare(b.FirstSeenAt), b.LastSeenAt.Compare(a.LastSeenAt))
	})

	// older is, of the processes first seen before the current one, the one
	// seen last: when it does not overlap enough, none does.
	var older *models.AgentBoot

	for _, newer := range live {
		if older != nil && !older.LastSeenAt.Before(newer.FirstSeenAt.Add(overlap)) {
			return &Shared{Since: newer.FirstSeenAt, OlderBootID: older.BootID, NewerBootID: newer.BootID}
		}

		if older == nil || newer.LastSeenAt.After(older.LastSeenAt) {
			older = newer
		}
	}

	return nil
}
