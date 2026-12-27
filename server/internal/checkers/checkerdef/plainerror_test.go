package checkerdef_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

func TestPlainErrorText(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ name, text, want string }{
		{"bare deadline", "context deadline exceeded", "the check timed out"},
		{"bare cancellation", "context canceled", "the check was interrupted"},
		{"wrapped deadline", "ping failed: context deadline exceeded", "ping failed: timed out"},
		{
			"http client timeout",
			`Get "https://acme.com": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`,
			`Get "https://acme.com": timed out while waiting for the response headers`,
		},
		{
			"http client timeout on connect",
			`Get "https://acme.com": net/http: request canceled while waiting for connection ` +
				`(Client.Timeout exceeded while awaiting headers)`,
			`Get "https://acme.com": timed out while connecting`,
		},
		{
			"http body timeout",
			"failed to read response body: context deadline exceeded " +
				"(Client.Timeout or context cancellation while reading body)",
			"failed to read response body: timed out while reading the response body",
		},
		{"unrelated", "connection refused", "connection refused"},
		{"empty", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, checkerdef.PlainErrorText(tt.text))
		})
	}
}

func TestPlainOutput(t *testing.T) {
	t.Parallel()

	const raw = "context deadline exceeded"

	r := require.New(t)
	output := map[string]any{
		"error":    "failed: " + raw,
		"rpcError": raw,
		"body":     raw,
		"count":    3,
		"steps":    []any{map[string]any{"nodes_error": raw, "name": raw}, "x"},
		"typed":    []map[string]any{{"error": raw}},
	}

	r.Equal(map[string]any{
		"error":    "failed: timed out",
		"rpcError": "the check timed out",
		"body":     raw,
		"count":    3,
		"steps":    []any{map[string]any{"nodes_error": "the check timed out", "name": raw}, "x"},
		"typed":    []map[string]any{{"error": "the check timed out"}},
	}, checkerdef.PlainOutput(output))

	// The checker's own maps are left alone.
	r.Equal("failed: "+raw, output["error"])
	r.Equal([]map[string]any{{"error": raw}}, output["typed"])

	r.Nil(checkerdef.PlainOutput(nil))
}
