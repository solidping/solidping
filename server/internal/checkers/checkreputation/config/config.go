// Package config holds the reputation check's configuration: the struct, its
// map parsing and serialization, its key constants and the whole offline rule
// set (ValidateSpec).
//
// It is deliberately free of the HTTP client the parent checkreputation
// package links, so `sp checks validate` can run the server's own validators
// against a config-as-code manifest. The parent keeps a type alias.
package config

import (
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// Providers of a reputation lookup.
const (
	// ProviderGoogleWebRisk is Google's Web Risk Lookup API, the default.
	ProviderGoogleWebRisk = "google-web-risk"
	// ProviderVirusTotal is VirusTotal, on self-hosted servers only.
	ProviderVirusTotal = "virustotal"
)

const (
	defaultTimeout = 10 * time.Second
	maxTimeout     = 30 * time.Second

	defaultMinDetections = 2
	maxMinDetections     = 20
)

// Config map keys, kept as constants so FromMap and GetConfig cannot drift.
const (
	KeyURL           = "url"
	KeyProvider      = "provider"
	KeyAPIKey        = "apiKey"
	KeyMinDetections = "minDetections"
	keyTimeout       = "timeout"
)

// ReputationConfig is the configuration of a reputation check: is this page
// on a list of dangerous sites.
type ReputationConfig struct {
	// URL is the page to look up. A bare host becomes https://<host>/.
	URL string `json:"url"`
	// Provider is google-web-risk (default) or virustotal (self-hosted only).
	Provider string `json:"provider,omitempty"`
	// APIKey is the key of the provider. A secret: encrypted at rest.
	APIKey string `json:"apiKey"`
	// MinDetections is VirusTotal only: how many engines must flag the page
	// before the check is down. 1 to 20, default 2.
	MinDetections int `json:"minDetections,omitempty"`
	// Timeout caps each API call; default 10s, max 30s.
	Timeout time.Duration `json:"timeout,omitempty"`
}

// NormalizeURL turns a bare host (or host/path) into an https URL. A value
// that already names a scheme is returned as it is.
func NormalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, "://") || strings.HasPrefix(raw, "${") {
		return raw
	}

	normalized := "https://" + raw
	if parsed, err := url.Parse(normalized); err == nil && parsed.Path == "" &&
		parsed.RawQuery == "" && parsed.Fragment == "" {
		normalized += "/"
	}

	return normalized
}

// NormalizeConfig implements checkerdef.ConfigNormalizer: a bare host is
// stored as the URL that is looked up.
func (c *ReputationConfig) NormalizeConfig(configMap map[string]any) (map[string]any, error) {
	raw, ok := configMap[KeyURL].(string)
	if !ok || NormalizeURL(raw) == raw {
		return configMap, nil
	}

	out := make(map[string]any, len(configMap))
	for key, value := range configMap {
		out[key] = value
	}

	out[KeyURL] = NormalizeURL(raw)

	return out, nil
}

// FromMap populates the configuration from a map.
func (c *ReputationConfig) FromMap(configMap map[string]any) error {
	for _, field := range []struct {
		key string
		dst *string
	}{{KeyURL, &c.URL}, {KeyProvider, &c.Provider}, {KeyAPIKey, &c.APIKey}} {
		if value, ok := configMap[field.key].(string); ok {
			*field.dst = strings.TrimSpace(value)
		} else if configMap[field.key] != nil {
			return checkerdef.NewConfigError(field.key, "must be a string")
		}
	}

	c.URL = NormalizeURL(c.URL)

	switch value := configMap[KeyMinDetections].(type) {
	case nil:
	case float64:
		if value != float64(int(value)) {
			return checkerdef.NewConfigError(KeyMinDetections, "must be a whole number")
		}

		c.MinDetections = int(value)
	case int:
		c.MinDetections = value
	default:
		return checkerdef.NewConfigError(KeyMinDetections, "must be a number")
	}

	if value, ok := configMap[keyTimeout].(string); ok {
		duration, err := time.ParseDuration(value)
		if err != nil {
			return checkerdef.NewConfigError(keyTimeout, "must be a valid duration string")
		}

		c.Timeout = duration
	} else if configMap[keyTimeout] != nil {
		return checkerdef.NewConfigError(keyTimeout, "must be a string")
	}

	return nil
}

// GetConfig returns the configuration as a map.
func (c *ReputationConfig) GetConfig() map[string]any {
	cfg := map[string]any{KeyURL: c.URL}

	if c.Provider != "" {
		cfg[KeyProvider] = c.Provider
	}

	if c.APIKey != "" {
		cfg[KeyAPIKey] = c.APIKey
	}

	if c.MinDetections != 0 {
		cfg[KeyMinDetections] = c.MinDetections
	}

	if c.Timeout != 0 {
		cfg[keyTimeout] = c.Timeout.String()
	}

	return cfg
}

// Validate checks the configuration without any network call.
func (c *ReputationConfig) Validate() error {
	if err := c.validateURL(); err != nil {
		return err
	}

	if c.Provider != "" && c.Provider != ProviderGoogleWebRisk && c.Provider != ProviderVirusTotal {
		return checkerdef.NewConfigErrorf(KeyProvider, "must be %s or %s",
			ProviderGoogleWebRisk, ProviderVirusTotal)
	}

	if c.APIKey == "" {
		return checkerdef.NewRequiredConfigError(KeyAPIKey)
	}

	if c.MinDetections != 0 && (c.MinDetections < 1 || c.MinDetections > maxMinDetections) {
		return checkerdef.NewConfigErrorf(KeyMinDetections, "must be between 1 and %d, got %d",
			maxMinDetections, c.MinDetections)
	}

	if c.Timeout != 0 && (c.Timeout < 0 || c.Timeout > maxTimeout) {
		return checkerdef.NewConfigErrorf(keyTimeout, "must be > 0 and <= 30s, got %s", c.Timeout.String())
	}

	return nil
}

// validateURL refuses what must not be sent to the provider, or what it could
// never list: the URL leaves this server.
func (c *ReputationConfig) validateURL() error {
	if c.URL == "" {
		return checkerdef.NewRequiredConfigError(KeyURL)
	}

	if strings.Contains(c.URL, "${") {
		return checkerdef.NewConfigError(KeyURL,
			"must not use a ${...} reference: the URL is sent to the provider as it is")
	}

	parsed, err := url.Parse(c.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return checkerdef.NewConfigError(KeyURL, "must be an http:// or https:// URL")
	}

	if parsed.User != nil {
		return checkerdef.NewConfigError(KeyURL,
			"must not carry credentials: the URL is sent to the provider")
	}

	return validateHost(parsed.Hostname())
}

// validateHost refuses a private address and a name with no dot: neither is a
// public web page, and both would tell the provider about the user's network.
func validateHost(host string) error {
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() ||
			addr.IsUnspecified() || addr.IsMulticast() {
			return checkerdef.NewConfigError(KeyURL,
				"must not be a private or loopback address: no public list knows it, "+
					"and it is sent to the provider")
		}

		return nil
	}

	if !strings.Contains(strings.TrimSuffix(host, "."), ".") {
		return checkerdef.NewConfigError(KeyURL,
			"must be a public host name with a dot (not localhost or a local name)")
	}

	return nil
}

// SecretFields implements credentials.SecretFielder: the API key is
// encrypted at rest and never echoed back.
func (c *ReputationConfig) SecretFields() []string {
	return []string{KeyAPIKey}
}

// TargetFields lists the config keys that decide where the key goes: only the
// provider. The URL is what is looked up, not who receives the key.
func (c *ReputationConfig) TargetFields() []string {
	return []string{KeyProvider}
}

// EffectiveProvider is the provider, with the default applied.
func (c *ReputationConfig) EffectiveProvider() string {
	if c.Provider == "" {
		return ProviderGoogleWebRisk
	}

	return c.Provider
}

// EffectiveMinDetections is minDetections, with the default applied.
func (c *ReputationConfig) EffectiveMinDetections() int {
	if c.MinDetections == 0 {
		return defaultMinDetections
	}

	return c.MinDetections
}

// ResolveTimeout returns the per-call timeout, 10s by default.
func (c *ReputationConfig) ResolveTimeout() time.Duration {
	if c.Timeout != 0 {
		return c.Timeout
	}

	return defaultTimeout
}

// Host is the host of the looked-up page, "" when it cannot be read.
func (c *ReputationConfig) Host() string {
	parsed, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}

	return parsed.Hostname()
}

var _ checkerdef.Config = (*ReputationConfig)(nil)
