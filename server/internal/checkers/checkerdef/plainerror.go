package checkerdef

import (
	"context"
	"strings"
)

// plainErrorReplacer rewrites the errors Go's own machinery returns when a
// budget runs out. They name the mechanism (a context, a client) and not what
// happened to the check. At a given position the first match wins, so the
// longer spellings come first.
var plainErrorReplacer = strings.NewReplacer( //nolint:gochecknoglobals // read-only table
	"net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)",
	"timed out while connecting",
	"net/http: request canceled (Client.Timeout exceeded while awaiting headers)",
	"timed out while waiting for the response headers",
	"context deadline exceeded (Client.Timeout exceeded while awaiting headers)",
	"timed out while waiting for the response headers",
	"context deadline exceeded (Client.Timeout or context cancellation while reading body)",
	"timed out while reading the response body",
	context.DeadlineExceeded.Error(), "timed out",
	context.Canceled.Error(), "interrupted",
)

// PlainErrorText returns the text of a check error without Go's internal
// wording: "ping failed: context deadline exceeded" becomes "ping failed:
// timed out". Any other text is returned as is.
//
// It is the safety net behind the checkers, which know what they were waiting
// for and should say it themselves ("no reply within 5s").
func PlainErrorText(text string) string {
	switch text {
	case context.DeadlineExceeded.Error():
		return "the check timed out"
	case context.Canceled.Error():
		return "the check was interrupted"
	}

	return plainErrorReplacer.Replace(text)
}

// PlainOutput returns output with PlainErrorText applied to its error texts, at
// any depth: the values of `error` and of the keys ending in it (`rpcError`,
// `nodes_error`). Everything else may quote the target (a body, a header) and
// is never touched. The caller's maps are never modified.
func PlainOutput(output map[string]any) map[string]any {
	plain, _ := plainMap(output)

	return plain
}

func plainMap(values map[string]any) (map[string]any, bool) {
	var out map[string]any

	for key, value := range values {
		plain, changed := plainValue(key, value)
		if !changed {
			continue
		}

		if out == nil {
			out = make(map[string]any, len(values))
			for k, v := range values {
				out[k] = v
			}
		}

		out[key] = plain
	}

	if out == nil {
		return values, false
	}

	return out, true
}

func plainValue(key string, value any) (any, bool) {
	switch typed := value.(type) {
	case string:
		if !strings.HasSuffix(strings.ToLower(key), OutputKeyError) {
			return value, false
		}

		plain := PlainErrorText(typed)

		return plain, plain != typed
	case map[string]any:
		return plainMap(typed)
	case []any:
		return plainSlice(key, typed)
	case []map[string]any:
		return plainSlice(key, typed)
	default:
		return value, false
	}
}

func plainSlice[T any](key string, items []T) ([]T, bool) {
	var out []T

	for idx, item := range items {
		plain, changed := plainValue(key, item)
		if !changed {
			continue
		}

		if out == nil {
			out = append([]T(nil), items...)
		}

		if typed, ok := plain.(T); ok {
			out[idx] = typed
		}
	}

	if out == nil {
		return items, false
	}

	return out, true
}
