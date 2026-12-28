package agentws_test

import (
	"strings"
	"testing"

	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/require"

	agentcrypto "github.com/fclairamb/solidping/server/internal/agents"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// What an agent says of the local networks its checks may reach lands on its
// workers row, from the description or from the claim of an agent that sends
// none; a report that makes no sense reads as "not reported" (spec
// 2026-12-27-04).
func TestAgentLANAccessIsStored(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	e := newEnv(t)
	drainOnCleanup(t, e)

	conn, identity, enrolled := e.enroll(e.mintToken(), "dc1-lan")
	stored := func() *models.AgentLANAccess { return workerRow(t, e, enrolled.AgentUID).AgentLANAccess }
	claim := func(access *agentcrypto.LANAccess) {
		claimJobs(t, conn, agentcrypto.ClientFrame{Version: "0.79.0", LANAccess: access})
	}

	claimJobs(t, conn, agentcrypto.ClientFrame{Version: "0.78.0"})
	r.Nil(stored(), "an older agent reports nothing")

	list := &models.AgentLANAccess{Mode: "list", Networks: []string{"192.168.1.0/24", "fd00:1::/64"}}

	claim(&agentcrypto.LANAccess{Mode: list.Mode, Networks: list.Networks})
	r.Equal(list, stored())

	claimJobs(t, conn, agentcrypto.ClientFrame{})
	r.Equal(list, stored(), "a claim without a report changes nothing")

	for _, mode := range []string{"all", "none", "default-all"} {
		claim(&agentcrypto.LANAccess{Mode: mode, Networks: []string{"ignored"}})
		r.Equal(&models.AgentLANAccess{Mode: mode, Networks: []string{}}, stored())
	}

	for _, wrong := range []*agentcrypto.LANAccess{
		{Mode: "everything"},
		{Mode: "list"},
		{Mode: "list", Networks: []string{"<b>lan</b>"}},
		{Mode: "list", Networks: strings.Split(strings.Repeat("10.0.0.0/8,", 300), ",")},
	} {
		claim(&agentcrypto.LANAccess{Mode: "all"})
		r.NotNil(stored())
		claim(wrong)
		r.Nil(stored(), "%+v", wrong)
	}

	// Described: its description says it, and the version on a claim no longer
	// means "nothing to report".
	again, _ := e.reconnect(identity, enrolled.AgentUID)
	describe := func(access *agentcrypto.LANAccess) {
		r.NoError(wsjson.Write(t.Context(), again, agentcrypto.ClientFrame{
			Type: agentcrypto.MsgTypeDescribe, Software: models.SoftwareSolidPing, Version: "0.79.0",
			CheckTypes: []string{"http"}, Capabilities: []string{}, LANAccess: access,
		}))
		claimJobs(t, again, agentcrypto.ClientFrame{Version: "0.79.0"})
	}

	describe(&agentcrypto.LANAccess{Mode: "none"})
	r.Equal("none", stored().Mode)

	describe(nil)
	r.Nil(stored(), "back to a version that does not report it")
}
