package backend

import (
	"context"
	"fmt"
	"slices"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkworker/checkjobsvc"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/secretref"
)

// Organization parameters on a deported agent (issue #1885).
//
// The server resolves `${param:…}` for its own workers, but it cannot open the
// secrets sealed for an organization's agents to replace a reference inside
// them. It sends the referenced values next to the job instead, sealed to this
// agent, and the references are replaced here, in memory.

// openParams opens a params envelope: a flat {name: value} object, nil when
// the job references no parameter.
func openParams(identities []string, envelope *string) (map[string]string, error) {
	if envelope == nil || *envelope == "" {
		return nil, nil //nolint:nilnil // no envelope means no parameter
	}

	plain, err := credentials.UnsealWithIdentities(*envelope, identities...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrParamsSealedForOthers, err)
	}

	params := make(map[string]string, len(plain))

	for name, value := range plain {
		if str, ok := value.(string); ok {
			params[name] = str
		}
	}

	return params, nil
}

// paramsResolver resolves `${param:…}` from the values the server sent. Any
// other reference is skipped, a parameter that was not sent included: the
// execution resolver then fails the run and names it.
func paramsResolver(params map[string]string) secretref.ResolveFunc {
	return func(_ context.Context, scheme, name string) (string, error) {
		value, ok := params[name]
		if scheme != secretref.SchemeParam || !ok {
			return "", secretref.ErrSkip
		}

		return value, nil
	}
}

// paramValues returns the values to mask in what the run reports.
func paramValues(params map[string]string) []string {
	values := make([]string, 0, len(params))

	for _, value := range params {
		if value != "" {
			values = append(values, value)
		}
	}

	slices.Sort(values)

	return values
}

// resolveJobParams replaces the job's sealed params by the overlay the worker
// lays over the config when it runs the check. The config keeps the
// references: it is what the logs print.
func resolveJobParams(ctx context.Context, identities []string, job *models.CheckJob) error {
	params, err := openParams(identities, job.ParamsSealed)
	if err != nil {
		return err
	}

	job.ParamsSealed = nil

	if len(params) == 0 {
		return nil
	}

	overlay, err := checkjobsvc.ParamOverlayWith(ctx, job.Config, paramsResolver(params))
	if err != nil {
		return err
	}

	job.ParamOverlay = overlay
	job.OverlaySecretValues = append(job.OverlaySecretValues, paramValues(params)...)

	return nil
}

// tunnelParamValues returns the parameter values sent with the tunnel hops of
// a job. An envelope that does not open is reported by buildTunnelHops.
func tunnelParamValues(identities []string, wireJob *agents.AgentJob) []string {
	blocks := wireJob.TunnelHops
	if len(blocks) == 0 && wireJob.Tunnel != nil {
		blocks = []agents.AgentJobTunnel{*wireJob.Tunnel}
	}

	var values []string

	for i := range blocks {
		if params, err := openParams(identities, blocks[i].ParamsSealed); err == nil {
			values = append(values, paramValues(params)...)
		}
	}

	return values
}
