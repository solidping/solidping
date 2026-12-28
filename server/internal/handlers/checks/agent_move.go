package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/listingtask"
	"github.com/fclairamb/solidping/server/internal/sealing"
)

// fieldToAgentUID is the wire name of the target of a move.
const fieldToAgentUID = "toAgentUid"

// ErrAgentNotFound means the source of a move is not an agent of the org.
var ErrAgentNotFound = errors.New("agent not found")

// MoveAgentChecksRequest is the body of POST /orgs/:org/agents/:uid/move-checks.
type MoveAgentChecksRequest struct {
	// ToAgentUID is an active agent of the same location, or null for any
	// agent. Required, so an empty body never unpins anything.
	ToAgentUID OptionalString `json:"toAgentUid"`
}

// MoveAgentChecksResponse is what a move did.
type MoveAgentChecksResponse struct {
	// Count is how many checks were moved.
	Count int `json:"count"`
	// CannotReadSecrets are the moved checks whose secrets the target cannot
	// open yet: they do not run until another agent shared them with it.
	CannotReadSecrets []checkagent.LocalCheck `json:"cannotReadSecrets"`
}

// MoveAgentChecks moves every check that only runs on an agent to another one
// of its location, or to any agent, in one transaction with a version per
// check (spec 2026-12-28-01). The source may be offline, revoked or deleted.
func (s *Service) MoveAgentChecks(
	ctx context.Context, orgSlug, sourceUID string, req *MoveAgentChecksRequest,
) (*MoveAgentChecksResponse, error) {
	ctx = withCallerChangeSource(ctx)

	org, err := s.db.GetOrganizationBySlug(ctx, orgSlug)
	if err != nil {
		return nil, ErrOrganizationNotFound
	}

	sourceUID = canonicalUID(sourceUID)

	target, err := s.moveTarget(ctx, org.UID, sourceUID, req)
	if err != nil {
		return nil, err
	}

	var targetUID *string
	if target != nil {
		targetUID = &target.UID
	}

	var moved []*models.Check

	if err := s.db.DB().RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var txErr error
		moved, txErr = moveChecks(ctx, tx, org.UID, sourceUID, targetUID)

		return txErr
	}); err != nil {
		return nil, fmt.Errorf("move the checks of the agent: %w", err)
	}

	// A crawl or a listing in progress was started for the previous agent.
	for _, check := range moved {
		s.cancelRuns(ctx, check.UID)
	}

	return &MoveAgentChecksResponse{
		Count: len(moved), CannotReadSecrets: s.unreadableChecks(ctx, target, moved),
	}, nil
}

// moveTarget resolves both ends of a move. A nil agent is "any agent".
func (s *Service) moveTarget(
	ctx context.Context, orgUID, sourceUID string, req *MoveAgentChecksRequest,
) (*models.Agent, error) {
	if !req.ToAgentUID.Set {
		return nil, &AgentChoiceError{Rule: AgentRuleUnknown, Message: "toAgentUid is required: an agent, or null for any"}
	}

	if _, err := uuid.Parse(sourceUID); err != nil {
		return nil, ErrAgentNotFound
	}

	found, err := checkagent.Load(ctx, s.db.DB(), orgUID, []string{sourceUID})
	if err != nil {
		return nil, err
	}

	source := found[sourceUID]
	if source == nil {
		return nil, ErrAgentNotFound
	}

	targetUID := chosenAgentUID(req.ToAgentUID.Value)
	if targetUID == nil {
		return nil, nil //nolint:nilnil // any agent of the location
	}

	if *targetUID == sourceUID {
		return nil, &AgentChoiceError{Rule: AgentRuleUnknown, Message: "the checks already run on this agent"}
	}

	return s.activeAgentIn(ctx, orgUID, *targetUID, source.Region)
}

// moveChecks is the transaction of a move: the checks, their jobs, a version
// each, and the listings of the new machine starting afresh.
func moveChecks(
	ctx context.Context, idb bun.IDB, orgUID, sourceUID string, targetUID *string,
) ([]*models.Check, error) {
	var rows []*models.Check

	if err := idb.NewSelect().Model(&rows).
		Where("organization_uid = ?", orgUID).
		Where("agent_uid = ?", sourceUID).
		Where("deleted_at IS NULL").
		Order("uid").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list the checks: %w", err)
	}

	for _, check := range rows {
		if err := moveCheck(ctx, idb, check.UID, targetUID); err != nil {
			return nil, fmt.Errorf("check %s: %w", check.UID, err)
		}
	}

	return rows, nil
}

func moveCheck(ctx context.Context, idb bun.IDB, checkUID string, targetUID *string) error {
	if err := db.EnsureCheckVersionBaseline(ctx, idb, checkUID); err != nil {
		return err
	}

	now := time.Now()

	// The job keeps its schedule: only who may claim it changes.
	_, checkErr := idb.NewUpdate().Model((*models.Check)(nil)).
		Set("agent_uid = ?", targetUID).Set("updated_at = ?", now).
		Where("uid = ?", checkUID).Exec(ctx)
	_, jobErr := idb.NewUpdate().Model((*models.CheckJob)(nil)).
		Set("agent_uid = ?", targetUID).Set("updated_at = ?", now).
		Where("check_uid = ?", checkUID).Exec(ctx)
	_, versionErr := db.RecordCheckVersion(ctx, idb, checkUID)

	return errors.Join(checkErr, jobErr, versionErr, listingtask.AgentChanged(ctx, idb, nil, checkUID))
}

// unreadableChecks lists the checks whose secrets the agent cannot open yet.
func (s *Service) unreadableChecks(
	ctx context.Context, agent *models.Agent, moved []*models.Check,
) []checkagent.LocalCheck {
	out := []checkagent.LocalCheck{}
	if agent == nil {
		return out
	}

	capabilities, _ := s.agentCapabilities(ctx, agent)

	for _, check := range moved {
		if !sealing.AgentOpens(agent, capabilities, check.ConfigSealed) {
			out = append(out, checkagent.LocalCheck{UID: check.UID, Slug: check.Slug, Name: check.Name})
		}
	}

	return out
}

// MoveAgentChecks handles POST /api/v1/orgs/:org/agents/:uid/move-checks.
func (h *Handler) MoveAgentChecks(writer http.ResponseWriter, req *http.Request) error {
	var body MoveAgentChecksRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return h.WriteValidationError(writer, "Invalid JSON", []base.ValidationErrorField{
			{Name: fieldBody, Message: msgInvalidJSON},
		})
	}

	resp, err := h.svc.MoveAgentChecks(req.Context(), httpx.Param(req, "org"), httpx.Param(req, "uid"), &body)

	var choiceErr *AgentChoiceError

	switch {
	case err == nil:
		return h.WriteJSON(writer, http.StatusOK, resp)
	case errors.Is(err, ErrOrganizationNotFound):
		return h.WriteErrorErr(
			writer, req, http.StatusNotFound, base.ErrorCodeOrganizationNotFound, "Organization not found", err)
	case errors.Is(err, ErrAgentNotFound):
		return h.WriteErrorErr(writer, req, http.StatusNotFound, base.ErrorCodeNotFound, "Agent not found", err)
	case errors.As(err, &choiceErr):
		return h.writeAgentChoiceError(writer, fieldToAgentUID, choiceErr)
	default:
		return h.WriteInternalError(writer, req, err)
	}
}

// writeAgentChoiceError answers a refused agent with a 400 naming its field.
func (h *Handler) writeAgentChoiceError(writer http.ResponseWriter, field string, err *AgentChoiceError) error {
	return h.WriteJSON(writer, http.StatusBadRequest, base.ValidationError{
		Title: "Invalid " + field,
		Code:  string(base.ErrorCodeValidationError),
		Fields: []base.ValidationErrorField{{
			Name: field, Message: err.Message, Code: CodeInvalidAgent, Rule: err.Rule,
		}},
	})
}
