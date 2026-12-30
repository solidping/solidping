package agentmode

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/resultscript"
)

// How many result scripts of one organization an agent runs at once: only the
// agent of a private location, which serves no other, gives it every slot.
const (
	sharedScripts    = 2
	dedicatedScripts = 4
)

// startFrom sets the limits a case must change, and puts them back after it.
func startFrom(t *testing.T, want int) {
	t.Helper()
	t.Cleanup(func() { resultscript.SetOneOrganization(false) })
	resultscript.SetOneOrganization(want == sharedScripts)
}

// storeIdentity gives the agent an identity enrolled in the region.
func storeIdentity(t *testing.T, cfg *config.Config, region string) {
	t.Helper()

	identity, _ := newTestIdentity(t)
	identity.Region = region
	persistIdentity(t.Context(), cfg, identity, false, slog.New(slog.DiscardHandler), nil)
}

// An agent that enrolled before knows its kind before it reaches the server. A
// system agent serves a shared region for every organization, so it keeps the
// limits, and so does one whose region is not known.
func TestRunResultScriptLimitsOfAStoredIdentity(t *testing.T) {
	for region, want := range map[string]int{
		"@dc1":      dedicatedScripts,
		"eu-west-1": sharedScripts,
		"":          sharedScripts,
	} {
		t.Run("region "+region, func(t *testing.T) {
			t.Chdir(t.TempDir())
			startFrom(t, want)

			cfg := agentConfig(t)
			cfg.Agent.ServerURL = "http://127.0.0.1:1"
			storeIdentity(t, cfg, region)

			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()

			require.ErrorContains(t, Run(ctx, cfg), "failed to register worker")
			require.Equal(t, want, resultscript.PerOrganization())
		})
	}
}

// The enrollment settles the kind, also when an agent that was of the other one
// enrolls again with a new token.
func TestRunResultScriptLimitsAfterEnrollment(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stored   string
		enrolled string
		want     int
	}{
		{"organization agent, first enrollment", "", "@dc1", dedicatedScripts},
		{"organization agent enrolled again as a system one", "@dc1", "eu-west-1", sharedScripts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			startFrom(t, tc.want)

			cfg := agentConfig(t)
			cfg.Agent.EnrollmentToken = "spe_token"

			if tc.stored != "" {
				storeIdentity(t, cfg, tc.stored)
			}

			runOnceOn(t, cfg, &hostileServer{region: tc.enrolled, refuseReconnect: true})
			require.Equal(t, tc.want, resultscript.PerOrganization())
		})
	}
}
