package sealing

import (
	"slices"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// AgentFingerprints lists the fingerprints of the keys an agent can open a
// sealed blob with: its own ones and the region keys it advertises. The claim
// only hands it a sealed job that names one of them. filtered is false for an
// agent no such rule applies to (a system agent, or one without any key).
func AgentFingerprints(agent *models.Agent, capabilities []string) ([]string, bool) {
	if !agent.Can(models.CapabilityStoredCredentials) {
		return []string{}, true
	}

	if agent.IsSystem() || (agent.SealingPublicKey == "" && agent.PreviousSealingPublicKey == nil &&
		agent.NextSealingKey() == "") {
		return nil, false
	}

	var fingerprints []string
	if agent.SealingPublicKey != "" {
		fingerprints = append(fingerprints, credentials.RecipientFingerprint(agent.SealingPublicKey))
	}

	// The next key (issue #1177 part C) opens what is sealed to it once the
	// region switched, before this connection reloaded the agent.
	if next := agent.NextSealingKey(); next != "" {
		fingerprints = append(fingerprints, credentials.RecipientFingerprint(next))
	}

	// During the re-wrap window after a rotation the agent still holds the old
	// identity, so it keeps claiming jobs sealed to it.
	if agent.PreviousSealingPublicKey != nil && *agent.PreviousSealingPublicKey != "" {
		fingerprints = append(fingerprints, credentials.RecipientFingerprint(*agent.PreviousSealingPublicKey))
	}

	return append(fingerprints, RegionKeyFingerprints(capabilities)...), true
}

// AgentOpens reports whether an agent can open a sealed envelope: always when
// there is none, or when no fingerprint rule applies to the agent. It answers
// what the claim will do (checkjobsvc.WithSealFingerprints).
func AgentOpens(agent *models.Agent, capabilities []string, envelope *string) bool {
	if envelope == nil || *envelope == "" {
		return true
	}

	own, filtered := AgentFingerprints(agent, capabilities)
	if !filtered {
		return true
	}

	sealed, err := credentials.SealedRecipientFingerprints(*envelope)
	if err != nil {
		return false
	}

	return slices.ContainsFunc(sealed, func(fingerprint string) bool { return slices.Contains(own, fingerprint) })
}
