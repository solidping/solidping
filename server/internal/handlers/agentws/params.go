package agentws

import (
	"context"
	"errors"
	"slices"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/secretref"
)

var (
	// errAgentLacksParams is the result of a job that references a parameter,
	// claimed by an agent too old to receive its value.
	errAgentLacksParams = errors.New(
		"this agent does not support parameters (${param:…}): upgrade it, or write the value in the check")
	// errParamsNoAgentKey is an org agent with no sealing key to ship the
	// parameter values to.
	errParamsNoAgentKey = errors.New(
		"parameters cannot be sent to this agent: it has no sealing key, upgrade it")
)

// sealForOrgAgent adds to a job claimed by an organization's own agent what
// the server resolves at claim: the broker settings of its MQTT integration
// and the values of the parameters it references.
func (h *Handler) sealForOrgAgent(
	ctx context.Context, state *connState, job *models.CheckJob, wireJob *agentcrypto.AgentJob,
) error {
	// Read before the integration's settings take the ConfigSealed slot.
	params, err := h.sealParamsForOrgAgent(
		ctx, state, job.OrganizationUID, job.CheckUID, job.Config, job.ConfigSealed)
	if err != nil {
		return err
	}

	wireJob.ParamsSealed = params

	return h.sealConnectionForOrgAgent(ctx, state.agent, job, wireJob)
}

// sealParamsForOrgAgent seals to an organization's agent the values of the
// parameters a check references (issue #1885): those of its public config and
// those recorded on its sealed secrets. The server cannot open these secrets,
// so it cannot replace the references itself as it does for a system agent.
// It returns nil when the check references none, and an error naming the
// parameter when one does not exist.
func (h *Handler) sealParamsForOrgAgent(
	ctx context.Context, state *connState, orgUID, checkUID string, config map[string]any, sealed *string,
) (*string, error) {
	names := secretref.ParamNames(config)
	if sealed != nil {
		names = append(names, credentials.SealedParamRefs(*sealed)...)
	}

	if len(names) == 0 {
		return nil, nil //nolint:nilnil // no reference, nothing to ship
	}

	if !slices.Contains(state.caps, agentcrypto.ParamsCapability) {
		return nil, errAgentLacksParams
	}

	recipient := state.agent.SingleRecipientKey()
	if recipient == "" {
		return nil, errParamsNoAgentKey
	}

	values := make(map[string]any, len(names))

	for _, name := range names {
		value, err := secretref.LookupParam(ctx, h.dbService, orgUID, name)
		if err != nil {
			return nil, err
		}

		values[name] = value
	}

	envelope, err := credentials.SealForRecipients([]string{recipient}, values)
	if err != nil {
		h.logger.ErrorContext(ctx, "failed to seal parameter values for agent",
			"error", err, "check_uid", checkUID, "agent", state.agent.UID)

		return nil, checkjobsvc.ErrSecretsUndecryptable
	}

	return &envelope, nil
}
