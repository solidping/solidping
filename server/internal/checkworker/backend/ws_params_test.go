package backend_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
)

// Organization parameters on an organization's agent (issue #1885).

const (
	paramCommunity     = "acme-community-42"
	paramCommunityRef  = "${param:snmp_community}"
	paramCommunityName = "snmp_community"
)

func sealTo(t *testing.T, recipient string, plain map[string]any) *string {
	t.Helper()

	envelope, err := credentials.SealForRecipients([]string{recipient}, plain)
	require.NoError(t, err)

	return &envelope
}

func snmpJob(t *testing.T, recipient string) agents.AgentJob {
	t.Helper()

	blob := browserBlob(t, recipient, map[string]any{"community": paramCommunityRef})

	return agents.AgentJob{
		UID: "job-1", CheckUID: "check-1", Type: string(checkerdef.CheckTypeSNMP), Period: "1m",
		Config:       map[string]any{"host": "nas.acme.com", "oid": "1.3.6.1.2.1.1.3.0"},
		ConfigSealed: &blob,
	}
}

func TestClaimFillsInAParameterInsideSealedSecrets(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	jobs, errs := claimWith(t, func(recipient string) []agents.AgentJob {
		job := snmpJob(t, recipient)
		job.ParamsSealed = sealTo(t, recipient, map[string]any{paramCommunityName: paramCommunity})

		return []agents.AgentJob{job}
	})

	r.Empty(errs)
	r.Len(jobs, 1)
	r.Equal(map[string]any{"community": paramCommunity}, jobs[0].ParamOverlay)
	r.Equal(paramCommunityRef, jobs[0].Config["community"], "the config the logs print keeps the reference")
	r.Equal([]string{paramCommunity}, jobs[0].OverlaySecretValues, "the value is masked in the result")
	r.Nil(jobs[0].ParamsSealed)
}

func TestClaimFillsInAParameterInThePublicConfig(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	jobs, errs := claimWith(t, func(recipient string) []agents.AgentJob {
		return []agents.AgentJob{{
			UID: "job-1", CheckUID: "check-1", Type: "http", Period: "1m",
			Config:       map[string]any{"url": "https://${param:host}/health"},
			ParamsSealed: sealTo(t, recipient, map[string]any{"host": "db.acme.com"}),
		}}
	})

	r.Empty(errs)
	r.Len(jobs, 1)
	r.Equal(map[string]any{"url": "https://db.acme.com/health"}, jobs[0].ParamOverlay)
	r.Equal("https://${param:host}/health", jobs[0].Config["url"])
}

func TestClaimRefusesParametersSealedForAnotherAgent(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	other, err := agents.GenerateAgentKeys()
	r.NoError(err)

	jobs, errs := claimWith(t, func(recipient string) []agents.AgentJob {
		job := snmpJob(t, recipient)
		job.ParamsSealed = sealTo(t, other.X25519Recipient, map[string]any{paramCommunityName: paramCommunity})

		return []agents.AgentJob{job}
	})

	r.Empty(jobs)
	r.Len(errs, 1)
	r.Contains(errs[0], "parameter values not sealed for this agent")
}

// TestClaimRefusesAParameterInABoundTarget: the binding covers the target as
// written, so a parameter in it would let the secrets follow a later edit of
// that parameter to another host.
func TestClaimRefusesAParameterInABoundTarget(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	build := func(url string) func(recipient string) []agents.AgentJob {
		return func(recipient string) []agents.AgentJob {
			config := map[string]any{"url": url, "body": "${param:body}"}
			blob := browserBlob(t, recipient, credentials.WithBinding(
				map[string]any{"password": "pw"}, "http", httpTargetFields(t), config))

			return []agents.AgentJob{{
				UID: "job-1", CheckUID: "check-1", Type: "http", Period: "1m",
				Config: config, ConfigSealed: &blob,
				ParamsSealed: sealTo(t, recipient, map[string]any{"host": "db.acme.com", "body": "ping"}),
			}}
		}
	}

	jobs, errs := claimWith(t, build("https://${param:host}/"))
	r.Empty(jobs)
	r.Len(errs, 1)
	r.Contains(errs[0], "cannot be used in the target")

	// Positive control: the same check with its host written out runs, and
	// the parameter of its body is filled in.
	jobs, errs = claimWith(t, build("https://db.acme.com/"))
	r.Empty(errs)
	r.Len(jobs, 1)
	r.Equal(map[string]any{"body": "ping"}, jobs[0].ParamOverlay)
}
