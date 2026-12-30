package checkagent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/sealing"
)

// Reason is why the agent chosen for a check does not run it.
type Reason string

// The reasons, in the order WhyNotRun gives them.
const (
	ReasonNone              Reason = ""
	ReasonDeleted           Reason = StatusDeleted
	ReasonRevoked           Reason = StatusRevoked
	ReasonOffline           Reason = StatusOffline
	ReasonCannotRunType     Reason = "cannotRunType"
	ReasonNoICMP            Reason = "noIcmp"
	ReasonCannotReadSecrets Reason = "cannotReadSecrets"
)

// Subject is what deciding whether an agent can run a check reads.
type Subject struct {
	CheckType string
	// Capabilities is what the agent last reported, nil when it never did;
	// Described says it comes from its description (see Capabilities).
	Capabilities []string
	Described    bool
	// Sealed is the check's sealed blob, nil when it has none.
	Sealed *string
}

// CapabilityReasons returns every reason the agent cannot run the check
// whatever its state, in order. An agent that never reported its capabilities
// gives no type or ping reason: nothing is known. Its secrets are still judged,
// from its keys.
func CapabilityReasons(agent *models.Agent, subject *Subject) []Reason {
	var reasons []Reason

	switch {
	case subject.Capabilities == nil:
	case !checkjobsvc.AgentRuns(subject.CheckType, subject.Capabilities, subject.Described):
		reasons = append(reasons, ReasonCannotRunType)
	case checkerdef.CheckType(subject.CheckType) == checkerdef.CheckTypeICMP &&
		checkjobsvc.NoICMPFromCapabilities(subject.Capabilities):
		reasons = append(reasons, ReasonNoICMP)
	}

	if !sealing.AgentOpens(agent, subject.Capabilities, subject.Sealed) {
		reasons = append(reasons, ReasonCannotReadSecrets)
	}

	return reasons
}

// WhyNotRun is why the chosen agent does not run the check at now, or
// ReasonNone. A nil agent is a deleted one.
func WhyNotRun(agent *models.Agent, now time.Time, subject *Subject) Reason {
	if agent == nil {
		return ReasonDeleted
	}

	if status := Status(agent, now); status != StatusOnline {
		return Reason(status)
	}

	if reasons := CapabilityReasons(agent, subject); len(reasons) > 0 {
		return reasons[0]
	}

	return ReasonNone
}

// WorkerReader is the slice of db.Service Capabilities needs.
type WorkerReader interface {
	GetWorkerBySlug(ctx context.Context, slug string) (*models.Worker, error)
}

// Capabilities is what an agent last reported it can do: its description, else
// its worker row. Nil when it never reported anything; described says it comes
// from the description.
func Capabilities(ctx context.Context, workers WorkerReader, agent *models.Agent) ([]string, bool, error) {
	if agent.Description != nil {
		return agent.Description.CapabilitySet(), true, nil
	}

	worker, err := workers.GetWorkerBySlug(ctx, agents.WorkerSlug(agent.UID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("read the capabilities of an agent: %w", err)
	}

	return worker.Capabilities, false, nil
}

// LoadAcrossOrgs returns agents by uid whatever their organization, revoked and
// deleted ones included. An unknown uid is absent from the map. For platform
// surfaces only: an org surface uses Load.
func LoadAcrossOrgs(ctx context.Context, idb bun.IDB, uids []string) (map[string]*models.Agent, error) {
	byUID := make(map[string]*models.Agent, len(uids))
	if len(uids) == 0 {
		return byUID, nil
	}

	var rows []*models.Agent

	if err := idb.NewSelect().Model(&rows).Where("uid IN (?)", bun.List(uids)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("load the chosen agents: %w", err)
	}

	for _, agent := range rows {
		byUID[agent.UID] = agent
	}

	return byUID, nil
}
