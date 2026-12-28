package models_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestAgentLANAccessRoundTrip(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	access := &models.AgentLANAccess{Mode: "list", Networks: []string{"10.0.0.0/8"}}

	value, err := access.Value()
	r.NoError(err)

	text, ok := value.(string)
	r.True(ok)

	for _, raw := range []any{text, []byte(text)} {
		var got models.AgentLANAccess
		r.NoError(got.Scan(raw))
		r.Equal(*access, got)
	}

	got := *access
	r.NoError(got.Scan(nil))
	r.Empty(got.Mode)
	r.ErrorIs(got.Scan(3), models.ErrAgentLANAccessScanType)
	r.ErrorContains(got.Scan("{"), "unmarshal")
}
