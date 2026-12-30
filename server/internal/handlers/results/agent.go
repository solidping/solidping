package results

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// ErrAgentFilterNeedsCheck is returned for an agentUid filter without checkUid:
// results.worker_uid has no index, so the check is what bounds the scan.
var ErrAgentFilterNeedsCheck = errors.New("agentUid requires checkUid")

// AgentRef names the agent of a private location that ran a result.
type AgentRef struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

// attachAgents sets responses[i].Agent for the rows an agent of the
// organization ran, when `with` asks for it. One query for the whole page, none
// when no row is a raw row of a private region. Cloud workers, system agents
// and other organizations' agents are never found, so never exposed.
func (s *Service) attachAgents(
	ctx context.Context, orgUID string, rows []*models.Result, responses []ResultResponse, with []string,
) error {
	if !buildWithSet(with)[withAgent] {
		return nil
	}

	uids := make(map[string]struct{})

	for _, row := range rows {
		if uid, ok := checkagent.ResultAgentUID(row); ok {
			uids[uid] = struct{}{}
		}
	}

	if len(uids) == 0 {
		return nil
	}

	agents, err := checkagent.Load(ctx, s.db.DB(), orgUID, slices.Sorted(maps.Keys(uids)))
	if err != nil {
		return err
	}

	for i, row := range rows {
		uid, ok := checkagent.ResultAgentUID(row)
		if !ok {
			continue
		}

		if agent := agents[uid]; agent != nil {
			responses[i].Agent = &AgentRef{UID: agent.UID, Name: agent.Name}
		}
	}

	return nil
}

// convertOne converts a single result, agent included.
func (s *Service) convertOne(
	ctx context.Context, orgUID string, result *models.Result, with []string,
) (ResultResponse, error) {
	responses := []ResultResponse{s.convertResultToResponse(result, with)}

	if err := s.attachAgents(ctx, orgUID, []*models.Result{result}, responses, with); err != nil {
		return ResultResponse{}, err
	}

	return responses[0], nil
}

// applyAgentFilter narrows the filter to the requested agents of the
// organization. A uid that is not one of them matches nothing, without saying
// whether it exists elsewhere.
func (s *Service) applyAgentFilter(
	ctx context.Context, orgUID string, requested []string, hasCheck bool, filter *models.ListResultsFilter,
) error {
	asked := false
	uids := make([]string, 0, len(requested))

	for _, value := range requested {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}

		asked = true

		// A non-UUID names no agent, and Postgres would reject it.
		if parsed, err := uuid.Parse(value); err == nil {
			uids = append(uids, parsed.String())
		}
	}

	if !asked {
		return nil
	}

	if !hasCheck {
		return ErrAgentFilterNeedsCheck
	}

	agents, err := checkagent.Load(ctx, s.db.DB(), orgUID, uids)
	if err != nil {
		return err
	}

	// Never nil: an empty list matches nothing. So does a checkUid that names
	// no check, which would otherwise scan the whole organization.
	filter.AgentUIDs = make([]string, 0, len(agents))

	if len(filter.CheckUIDs) > 0 {
		filter.AgentUIDs = slices.AppendSeq(filter.AgentUIDs, maps.Keys(agents))
	}

	// Only raw rows have an agent: say so, so the raw window and the archive
	// apply. A request for rollups alone stays as it is, and matches nothing.
	if len(filter.PeriodTypes) == 0 || slices.Contains(filter.PeriodTypes, models.PeriodTypeRaw) {
		filter.PeriodTypes = []string{models.PeriodTypeRaw}
	}

	return nil
}
