package config

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// varNowMs is the current Unix time in milliseconds; `$now` is in seconds.
const varNowMs = "$nowMs"

// relativeTimeRe matches a time-relative value: `$now` or `$nowMs`, then an
// optional `+` or `-` and an unsigned Go duration.
var relativeTimeRe = regexp.MustCompile(`^(\$nowMs|\$now)(?:\s*([+-])\s*([0-9.]\S*))?$`)

// UsesRelativeTime reports whether the node compares a number with the current
// time. The importers and exporters of other tools have no equivalent for it.
func (n *AssertionNode) UsesRelativeTime() bool {
	return isNumericOperator(n.Operator) && strings.HasPrefix(strings.TrimSpace(n.Value), "$")
}

// resolveRelativeTime turns `$now - 2h` (Unix seconds) or `$nowMs - 2h` (Unix
// milliseconds) into the number it stands for at now. ok is false when value is
// not such an expression.
func resolveRelativeTime(value string, now time.Time) (string, bool) {
	match := relativeTimeRe.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return "", false
	}

	if match[3] != "" {
		offset, err := time.ParseDuration(match[3])
		if err != nil {
			return "", false
		}

		if match[2] == "-" {
			offset = -offset
		}

		now = now.Add(offset)
	}

	if match[1] == varNowMs {
		return strconv.FormatInt(now.UnixMilli(), 10), true
	}

	return strconv.FormatInt(now.Unix(), 10), true
}

// isNumericValue reports whether a numeric operator can compare against value.
func isNumericValue(value string) bool {
	if _, err := strconv.ParseFloat(value, 64); err == nil {
		return true
	}

	_, ok := resolveRelativeTime(value, time.Time{})

	return ok
}

// formatActual renders a document value for the result. A JSON number is
// decoded as a float64, which %v prints as 1.73e+12: a numeric comparison
// writes it in full, so it reads like the number it is compared with.
func formatActual(actual string, value any, numeric bool) string {
	if f, ok := value.(float64); ok && numeric {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}

	return actual
}
