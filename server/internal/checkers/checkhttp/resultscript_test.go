package checkhttp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// A result script reads the body even when no assertion needs it.
func TestBodyReachesThePayloadSink(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"queue":12}`))
	}))
	t.Cleanup(server.Close)

	sink := &checkerdef.PayloadSink{}
	ctx := checkerdef.WithPayloadSink(t.Context(), sink)

	result, err := (&HTTPChecker{}).Execute(ctx, &HTTPConfig{URL: server.URL})
	r.NoError(err)
	r.Equal(checkerdef.StatusUp, result.Status)

	body, truncated, ok := sink.Payload()
	r.True(ok)
	r.False(truncated)
	r.JSONEq(`{"queue":12}`, string(body))
}
