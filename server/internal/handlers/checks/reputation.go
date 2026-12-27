package checks

import (
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	reputationconfig "github.com/fclairamb/solidping/server/internal/checkers/checkreputation/config"
	"github.com/fclairamb/solidping/server/internal/config"
)

// msgVirusTotalNotInSaaS refuses VirusTotal on the hosted service, private
// locations included: its public API must not be used by a commercial service.
const msgVirusTotalNotInSaaS = "VirusTotal is available on self-hosted servers only, use google-web-risk"

// msgProviderNeedsKey asks for the key of the new provider.
const msgProviderNeedsKey = "enter the API key of the new provider: a key is never sent to the other one"

// reputationProvider is the provider of a reputation config, default applied.
func reputationProvider(configMap map[string]any) string {
	if provider, ok := configMap[reputationconfig.KeyProvider].(string); ok && provider != "" {
		return provider
	}

	return reputationconfig.ProviderGoogleWebRisk
}

// validateReputationProvider refuses VirusTotal in SaaS mode.
func (s *Service) validateReputationProvider(checkType string, effective map[string]any) error {
	if checkerdef.CheckType(checkType) != checkerdef.CheckTypeReputation ||
		s.deploymentMode != config.DeploymentModeSaaS ||
		reputationProvider(effective) != reputationconfig.ProviderVirusTotal {
		return nil
	}

	return checkerdef.NewConfigError(reputationconfig.KeyProvider, msgVirusTotalNotInSaaS)
}

// assertProviderKeyKept refuses an update that changes the provider of a
// reputation check and keeps the stored key, which would send it to the other
// provider. patch is the config of the request: a key it carries, or a sealed
// blob, replaces the stored one.
func assertProviderKeyKept(checkType string, stored, merged, patch map[string]any, sealed bool) error {
	if checkerdef.CheckType(checkType) != checkerdef.CheckTypeReputation || sealed ||
		reputationProvider(stored) == reputationProvider(merged) ||
		hasSecretValue(patch[reputationconfig.KeyAPIKey]) {
		return nil
	}

	return checkerdef.NewConfigError(reputationconfig.KeyAPIKey, msgProviderNeedsKey)
}
