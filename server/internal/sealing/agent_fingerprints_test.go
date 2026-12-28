package sealing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/sealing"
)

// AgentOpens answers what the claim will do with a sealed job.
func TestAgentOpens(t *testing.T) {
	t.Parallel()

	own, previous, foreign := newRecipient(t), newRecipient(t), newRecipient(t)

	sealed := func(recipient string) *string {
		envelope, err := credentials.SealForRecipients([]string{recipient}, map[string]any{"password": "x"})
		require.NoError(t, err)

		return &envelope
	}

	agent := models.NewAgent("org", "@office", "umbrel", "ed", own, "fp")
	agent.PreviousSealingPublicKey = &previous

	keyless := models.NewAgent("org", "@office", "old", "ed2", "", "fp2")
	garbage, empty := "not an envelope", ""

	cases := map[string]struct {
		agent    *models.Agent
		envelope *string
		want     bool
	}{
		"no secret":           {agent: agent, want: true},
		"empty envelope":      {agent: agent, envelope: &empty, want: true},
		"its key":             {agent: agent, envelope: sealed(own), want: true},
		"its previous key":    {agent: agent, envelope: sealed(previous), want: true},
		"another agent's key": {agent: agent, envelope: sealed(foreign)},
		"unreadable envelope": {agent: agent, envelope: &garbage},
		"no key: no rule":     {agent: keyless, envelope: sealed(foreign), want: true},
	}

	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, sealing.AgentOpens(tt.agent, nil, tt.envelope))
		})
	}
}
