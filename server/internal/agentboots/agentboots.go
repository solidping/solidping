// Package agentboots records the processes ("boots") seen under each agent's
// identity (spec 2026-12-30-01). It is what tells an agent that restarted from
// two live processes that share the same keys.
//
// Every timestamp is written with the database's clock, never a replica's, so
// that rows written through different server replicas compare.
package agentboots

import (
	"context"
	"fmt"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/schema"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

const (
	// SharedOverlap is how long two processes must be seen side by side before
	// the identity counts as shared. A rolling update or a restart overlaps for
	// less.
	SharedOverlap = 2 * time.Minute
	// Retention is how long a process is remembered after it was last seen.
	Retention = 7 * 24 * time.Hour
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

// Connect records that a process connected. An empty connID leaves the stored
// connection alone.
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

	return nil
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

// List returns the known processes of the given agents, by agent UID.
func List(ctx context.Context, idb bun.IDB, agentUIDs ...string) (map[string][]models.AgentBoot, error) {
	if len(agentUIDs) == 0 {
		return map[string][]models.AgentBoot{}, nil
	}

	var rows []models.AgentBoot
	if err := idb.NewSelect().Model(&rows).
		Where("agent_uid IN (?)", bun.List(agentUIDs)).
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
	var found *Shared

	liveAfter := now.Add(-window)

	for i := range boots {
		older := &boots[i]
		if !older.LastSeenAt.After(liveAfter) {
			continue
		}

		for j := range boots {
			newer := &boots[j]
			if i == j || !newer.LastSeenAt.After(liveAfter) || newer.FirstSeenAt.Before(older.FirstSeenAt) ||
				older.LastSeenAt.Before(newer.FirstSeenAt.Add(overlap)) {
				continue
			}

			if found == nil || newer.FirstSeenAt.Before(found.Since) {
				found = &Shared{Since: newer.FirstSeenAt, OlderBootID: older.BootID, NewerBootID: newer.BootID}
			}
		}
	}

	return found
}
