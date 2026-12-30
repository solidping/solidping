// Package checkagent reads the one agent a check of a private location runs
// on (checks.agent_uid, spec 2026-12-28-01): its state, and the checks that
// depend on it. A deleted agent keeps its row, so its name still resolves.
package checkagent

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// The states of a chosen agent on the API.
const (
	StatusOnline  = "online"
	StatusOffline = "offline"
	StatusRevoked = "revoked"
	StatusDeleted = "deleted"
)

// Status is the state of an agent at now. Liveness is regions.IsAgentLive, so
// no surface disagrees with another.
func Status(agent *models.Agent, now time.Time) string {
	switch {
	case agent.DeletedAt != nil:
		return StatusDeleted
	case agent.Status == models.AgentStatusRevoked:
		return StatusRevoked
	case regions.IsAgentLive(agent.Status, agent.LastSeenAt, agent.MaxIdleSeconds(), now):
		return StatusOnline
	default:
		return StatusOffline
	}
}

// ResultAgentUID returns the uid under which the agent of a private location
// is looked up for a result: a raw row of a private region (`@…`) with a
// worker (an agent's worker row has the agent's uid). It only says where to
// look: the uid names an agent only when Load finds it in the organization.
func ResultAgentUID(result *models.Result) (string, bool) {
	if result == nil || result.PeriodType != models.PeriodTypeRaw || result.WorkerUID == nil ||
		result.Region == nil || !regions.IsPrivateRegion(*result.Region) {
		return "", false
	}

	return *result.WorkerUID, true
}

// Load returns agents of an organization by uid, revoked and deleted ones
// included. An unknown uid is absent from the map.
func Load(ctx context.Context, idb bun.IDB, orgUID string, uids []string) (map[string]*models.Agent, error) {
	byUID := make(map[string]*models.Agent, len(uids))
	if len(uids) == 0 {
		return byUID, nil
	}

	var rows []*models.Agent

	if err := idb.NewSelect().Model(&rows).
		Where("organization_uid = ?", orgUID).
		Where("uid IN (?)", bun.List(uids)).
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("load the agents of checks: %w", err)
	}

	for _, agent := range rows {
		byUID[agent.UID] = agent
	}

	return byUID, nil
}

// Counts returns, per agent, how many checks of the organization run only on
// it. enabledOnly leaves the paused ones out.
func Counts(ctx context.Context, idb bun.IDB, orgUID string, enabledOnly bool) (map[string]int, error) {
	var rows []struct {
		AgentUID string `bun:"agent_uid"`
		Count    int    `bun:"count"`
	}

	query := idb.NewSelect().Model((*models.Check)(nil)).
		ColumnExpr("agent_uid").
		ColumnExpr("COUNT(*) AS count").
		Where("organization_uid = ?", orgUID).
		Where("agent_uid IS NOT NULL").
		Where("deleted_at IS NULL").
		GroupExpr("agent_uid")

	if enabledOnly {
		query = query.Where("enabled = ?", true)
	}

	if err := query.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("count the checks of agents: %w", err)
	}

	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[row.AgentUID] = row.Count
	}

	return counts, nil
}

// NotOnlineError refuses to run a check now: the one agent it runs on cannot
// take the run.
type NotOnlineError struct {
	Name   string
	Status string
}

func (e *NotOnlineError) Error() string {
	return fmt.Sprintf("this check only runs on the agent %q, which is %s", e.Name, e.Status)
}

// AssertOnline returns a *NotOnlineError when the check runs on one agent and
// that agent is not online: nobody else would take the run.
func AssertOnline(ctx context.Context, idb bun.IDB, check *models.Check) error {
	if check.AgentUID == nil {
		return nil
	}

	var agent models.Agent

	err := idb.NewSelect().Model(&agent).
		Where("organization_uid = ?", check.OrganizationUID).
		Where("uid = ?", *check.AgentUID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return &NotOnlineError{Name: *check.AgentUID, Status: StatusDeleted}
	}

	if err != nil {
		return fmt.Errorf("load the agent of the check: %w", err)
	}

	if status := Status(&agent, time.Now()); status != StatusOnline {
		return &NotOnlineError{Name: agent.Name, Status: status}
	}

	return nil
}

// Dependent is an agent that enabled checks only run on.
type Dependent struct {
	Agent *models.Agent
	// Checks is how many enabled checks only run on it.
	Checks int
}

// Dependents returns the agents of a private region that enabled checks only
// run on, ordered by name, revoked and deleted agents included.
func Dependents(ctx context.Context, idb bun.IDB, orgUID, region string) ([]Dependent, error) {
	counts, err := Counts(ctx, idb, orgUID, true)
	if err != nil {
		return nil, err
	}

	found, err := Load(ctx, idb, orgUID, slices.Collect(maps.Keys(counts)))
	if err != nil {
		return nil, err
	}

	dependents := make([]Dependent, 0, len(found))

	for uid, agent := range found {
		if agent.Region == region {
			dependents = append(dependents, Dependent{Agent: agent, Checks: counts[uid]})
		}
	}

	slices.SortFunc(dependents, func(left, right Dependent) int {
		return cmp.Or(cmp.Compare(left.Agent.Name, right.Agent.Name), cmp.Compare(left.Agent.UID, right.Agent.UID))
	})

	return dependents, nil
}
