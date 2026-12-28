package checkerdef

import (
	"net"
	"net/url"
	"strings"
)

// LooksAtItsAgent reports whether a check looks at the machine that runs it,
// so that two agents of one private location give two different answers (spec
// 2026-12-28-01): what IsHostLocal covers, and a target on localhost. A docker
// check of a remote tcp:// daemon is the exception: IsHostLocal covers it by
// type, but every agent reaches the same daemon.
//
// It only suggests to choose the agent of a check. IsHostLocal stays the
// security gate of SaaS mode, and is not changed by this rule. A tunneled
// check never looks at its agent: its target is on the far side.
func LooksAtItsAgent(checkType CheckType, cfg Config, raw map[string]any) bool {
	if checkType.IsPassive() || stringConfigField(raw, TunnelCheckUIDConfigKey) != "" {
		return false
	}

	if checkType == CheckTypeDocker {
		if _, _, isSocket := DockerSocketOf(cfg); isSocket {
			return true
		}

		return hasLoopbackTarget(raw)
	}

	return IsHostLocal(checkType, cfg) || hasLoopbackTarget(raw)
}

// hasLoopbackTarget reports whether the config names a target on the machine
// that runs the check: its host, url or target, or one of its brokers (kafka).
func hasLoopbackTarget(raw map[string]any) bool {
	if host := ExtractTargetHost(raw); host != nil && isLoopbackHost(*host) {
		return true
	}

	switch brokers := raw["brokers"].(type) {
	case []any:
		for _, broker := range brokers {
			if value, ok := broker.(string); ok && isLoopbackHost(value) {
				return true
			}
		}
	case []string:
		for _, broker := range brokers {
			if isLoopbackHost(broker) {
				return true
			}
		}
	}

	return false
}

// isLoopbackHost reports whether host, with or without a port, is localhost,
// an address of 127.0.0.0/8, or ::1.
func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)

	if strings.Contains(host, "://") {
		parsed, err := url.Parse(host)
		if err != nil {
			return false
		}

		host = parsed.Hostname()
	} else if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}

	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if strings.EqualFold(host, "localhost") {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
