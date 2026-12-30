package checkjobsvc

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/agentboots"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// BootConnection is a connection of a deported agent's process.
type BootConnection struct {
	AgentUID  string
	WorkerUID string
	// BootID is the random ID the process sends on enroll and reconnect. Empty
	// for an agent too old to send one.
	BootID string
	// ConnID identifies the connection. Empty records the process without a
	// connection.
	ConnID string
}

// BootOutcome is what a connection did to the leases of the agent's other
// processes.
type BootOutcome struct {
	// Released is how many leases were freed at once.
	Released int
	// FirstSeenAt is when the process first connected, on the database's clock.
	// Zero when the connection carried no usable boot ID.
	FirstSeenAt time.Time
	// Unproven are the processes that had an open connection when this new one
	// connected. An open connection is not proof of life (a power cut leaves
	// one behind), so the caller asks them for a sign of life, then calls
	// ReleaseSilentBootLeases. Empty: nothing to wait for.
	Unproven []string

	// claimedBefore keeps the release to the leases taken before the
	// connection. It is compared with check_jobs.updated_at, which every
	// replica writes with its own clock; that is safe because the boot ID
	// already protects the leases of every live process.
	claimedBefore time.Time
}

// AgentBootRelease frees the leases a restarted agent process left behind,
// without touching those of a live process that shares the agent's keys (specs
// 2026-11-14-03 and 2026-12-30-01).
type AgentBootRelease interface {
	// ReleaseLeasesOnNewBoot records the connection of an agent process
	// (agent_boots, and workers.boot_id for replicas that predate that table)
	// and frees the leases of the process it replaces, in one transaction:
	//
	//   - A known process never frees anything: it only reconnected.
	//   - The first boot ID an agent ever reports is only stored: there is no
	//     way to tell whether the process changed.
	//   - A new process, while no other one has an open connection, is a
	//     restart: every lease but its own is freed.
	//   - A new process while others have an open connection frees nothing yet:
	//     they are returned in BootOutcome.Unproven.
	//
	// A connection without a boot ID does nothing. A failure leaves nothing
	// recorded, so the next connection tries again.
	ReleaseLeasesOnNewBoot(ctx context.Context, conn *BootConnection) (*BootOutcome, error)

	// ReleaseSilentBootLeases ends the wait for a sign of life: it frees the
	// leases of the Unproven processes that were not heard from since the
	// connection, and returns how many. The leases of a live process, and those
	// of the connecting one, are never touched. Leases without a boot ID are
	// freed only when no other process is alive: they could be its own.
	//
	// When the connection ends or the server stops before this is called,
	// nothing is freed and the leases expire normally. The same goes for a
	// process that exits after it was seen alive.
	ReleaseSilentBootLeases(ctx context.Context, conn *BootConnection, outcome *BootOutcome) (int, error)
}

// maxBootIDLen caps the boot ID a client may store. The agent sends a UUID.
const maxBootIDLen = 64

// ValidBootID reports whether a boot ID sent by an agent is usable.
func ValidBootID(bootID string) bool {
	return bootID != "" && len(bootID) <= maxBootIDLen
}

// ReleaseLeasesOnNewBoot implements AgentBootRelease.
func (s *serviceImpl) ReleaseLeasesOnNewBoot(ctx context.Context, conn *BootConnection) (*BootOutcome, error) {
	outcome := &BootOutcome{claimedBefore: time.Now()}

	if !ValidBootID(conn.BootID) {
		return outcome, nil
	}

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		previous, err := lockWorkerBoot(ctx, tx, conn.WorkerUID)
		if err != nil {
			return err
		}

		before, err := agentboots.List(ctx, tx, conn.AgentUID)
		if err != nil {
			return err
		}

		if err = recordBoot(ctx, tx, conn, outcome); err != nil {
			return err
		}

		if !previous.Valid || previous.String == conn.BootID {
			return nil
		}

		others := before[conn.AgentUID]
		for i := range others {
			boot := &others[i]
			if boot.BootID == conn.BootID {
				outcome.Unproven = nil

				return nil
			}

			if boot.ConnID != nil {
				outcome.Unproven = append(outcome.Unproven, boot.BootID)
			}
		}

		if len(outcome.Unproven) > 0 {
			return nil
		}

		outcome.Released, err = releaseBootLeases(ctx, tx, conn.WorkerUID, outcome.claimedBefore,
			[]string{conn.BootID}, true)

		return err
	})
	if err != nil {
		return nil, err
	}

	return outcome, nil
}

// lockWorkerBoot returns the last boot ID stored on the workers row (invalid:
// none), and locks the row (the whole database on SQLite) so that two processes
// connecting at the same time see each other.
func lockWorkerBoot(ctx context.Context, tx bun.Tx, workerUID string) (sql.NullString, error) {
	var bootID sql.NullString

	if err := tx.NewUpdate().Model((*models.Worker)(nil)).
		Set("boot_id = boot_id").
		Where("uid = ?", workerUID).
		Returning("boot_id").
		Scan(ctx, &bootID); err != nil {
		return bootID, fmt.Errorf("failed to read the worker boot ID: %w", err)
	}

	return bootID, nil
}

// recordBoot stores the connection and sets outcome.FirstSeenAt.
func recordBoot(ctx context.Context, tx bun.Tx, conn *BootConnection, outcome *BootOutcome) error {
	if err := agentboots.Connect(ctx, tx, conn.AgentUID, conn.BootID, conn.ConnID); err != nil {
		return err
	}

	if err := tx.NewSelect().Model((*models.AgentBoot)(nil)).
		Column("first_seen_at").
		Where("agent_uid = ?", conn.AgentUID).
		Where("boot_id = ?", conn.BootID).
		Scan(ctx, &outcome.FirstSeenAt); err != nil {
		return fmt.Errorf("failed to read the agent process: %w", err)
	}

	if _, err := tx.NewUpdate().Model((*models.Worker)(nil)).
		Set("boot_id = ?", conn.BootID).
		Where("uid = ?", conn.WorkerUID).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record the worker boot ID: %w", err)
	}

	return nil
}

// ReleaseSilentBootLeases implements AgentBootRelease.
func (s *serviceImpl) ReleaseSilentBootLeases(
	ctx context.Context, conn *BootConnection, outcome *BootOutcome,
) (int, error) {
	boots, err := agentboots.List(ctx, s.db, conn.AgentUID)
	if err != nil {
		return 0, err
	}

	// Both timestamps come from the database's clock.
	alive := []string{conn.BootID}

	for i := range boots[conn.AgentUID] {
		boot := &boots[conn.AgentUID][i]
		if boot.BootID != conn.BootID && boot.LastSeenAt.After(outcome.FirstSeenAt) {
			alive = append(alive, boot.BootID)
		}
	}

	silent := 0

	for _, bootID := range outcome.Unproven {
		if !slices.Contains(alive, bootID) {
			silent++
		}
	}

	if silent == 0 {
		return 0, nil
	}

	return releaseBootLeases(ctx, s.db, conn.WorkerUID, outcome.claimedBefore, alive, len(alive) == 1)
}

// releaseBootLeases frees the worker's leases claimed before claimedBefore by a
// process that is not in alive, and remembers their tokens so that a late
// result says why it lost its lease. unattributed includes the leases that name
// no process.
func releaseBootLeases(
	ctx context.Context, idb bun.IDB, workerUID string, claimedBefore time.Time, alive []string, unattributed bool,
) (int, error) {
	// NULL NOT IN (...) is NULL, so the condition alone leaves the leases
	// without a boot ID out.
	owner := "lease_boot_id NOT IN (?)"
	if unattributed {
		owner = "(lease_boot_id IS NULL OR lease_boot_id NOT IN (?))"
	}

	return execWorkerRelease(ctx, workerLeaseRelease(idb, workerUID, claimedBefore).
		// SET reads the row before the update: this is the freed token.
		Set("revoked_lease_token = lease_token").
		Where(owner, bun.List(alive)))
}
