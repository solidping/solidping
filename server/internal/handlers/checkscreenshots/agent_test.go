package checkscreenshots_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// A capture on a check whose agent is away is refused at once, saying which
// agent (spec 2026-12-28-01).
func TestCaptureNeedsTheAgentOnline(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	f := setup(t)
	seen := time.Now().Add(-time.Hour)
	agent := models.NewAgent(f.org.UID, "@office", "umbrel", "ed", "age1", "fp")
	agent.LastSeenAt = &seen
	_, err := f.db.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	check := models.NewCheck(f.org.UID, "intranet", "browser")
	check.Regions = []string{"@office"}
	check.AgentUID = &agent.UID
	r.NoError(f.db.CreateCheck(ctx, check))

	rec := f.do(t, http.MethodPost, f.capturePath("acme", check.UID))
	r.Equal(http.StatusConflict, rec.Code, rec.Body.String())
	r.Contains(rec.Body.String(), "umbrel")

	r.NoError(f.db.UpdateAgentLastSeen(ctx, agent.UID, time.Now()))

	rec = f.do(t, http.MethodPost, f.capturePath("acme", check.UID))
	r.NotContains(rec.Body.String(), "only runs on the agent")
}
