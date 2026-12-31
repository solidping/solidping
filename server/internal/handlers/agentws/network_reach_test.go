package agentws_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/agentws"
)

func lanList(networks ...string) *models.AgentLANAccess {
	return &models.AgentLANAccess{Mode: "list", Networks: networks}
}

// Which access allows something another one does not: what decides whether a
// refused run is worth handing over.
func TestNetworkReach(t *testing.T) {
	t.Parallel()

	all := &models.AgentLANAccess{Mode: "all"}

	tests := []struct {
		name        string
		one, other  *models.AgentLANAccess
		more, wider bool
	}{
		{"all and public", all, lanList("public"), true, true},
		{"public and all", lanList("public"), all, false, false},
		{"all and all by default", all, &models.AgentLANAccess{Mode: "default-all"}, false, false},
		{"a missing report counts as all", nil, lanList("public", "private"), true, true},
		{"public and private", lanList("public"), lanList("private"), true, true},
		{"private and public", lanList("private"), lanList("public"), true, false},
		{"another order", lanList("10.0.0.0/8", "fc00::/7"), lanList("fc00::/7", "10.0.0.0/8"), false, false},
		{"a network inside a listed one", lanList("192.168.1.0/24"), lanList("192.168.0.0/16"), false, false},
		{"a network around a listed one", lanList("192.168.0.0/16"), lanList("192.168.1.0/24"), true, true},
		{"a private network and private", lanList("192.168.1.0/24"), lanList("private"), false, false},
		{"private and a private network", lanList("private"), lanList("10.0.0.0/8"), true, true},
		{"a public network and public", lanList("203.0.113.0/24"), lanList("public"), false, false},
		{"loopback and public", lanList("127.0.0.0/8"), lanList("public", "private"), true, false},
		{"two different networks", lanList("10.0.0.0/8"), lanList("192.168.1.0/24"), true, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			more, wider := agentws.CompareReach(tt.one, tt.other)
			require.Equal(t, tt.more, more, "allows more")
			require.Equal(t, tt.wider, wider, "wider")
		})
	}
}
