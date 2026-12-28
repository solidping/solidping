package checkdomain

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/egress"
)

// TestRDAPObeysAgentWithoutPublic: RDAP servers are public services this
// package chose, so a guard that allows public addresses is not consulted, but
// an agent limited to its local networks does not contact them.
func TestRDAPObeysAgentWithoutPublic(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	var hits atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)

		_, _ = w.Write([]byte(`{"services":[]}`))
	}))
	t.Cleanup(server.Close)

	client := newRDAPClient()
	client.bootstrapURL = server.URL

	refusing := egress.New(false, egress.WithAgentPolicy(nil, true), egress.WithoutPublic())
	ctx, rec := egress.WithRecorder(egress.WithGuard(t.Context(), refusing))

	_, err := client.bootstrapDocument(ctx)
	r.ErrorIs(err, egress.ErrDenied)
	r.NotNil(rec.Denied(), "the refusal is recorded on the execution")
	r.Zero(hits.Load())

	// Positive control: the default policy of a new agent.
	allowing := egress.New(false, egress.WithAgentPolicy(nil, true))
	_, err = client.bootstrapDocument(egress.WithGuard(t.Context(), allowing))
	r.NoError(err)
	r.Equal(int32(1), hits.Load())
}
