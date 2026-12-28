package checkrunnow_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checkrunnow"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// "Run now" on a check whose agent is away says so instead of waiting for a
// run nobody takes (spec 2026-12-28-01).
func TestRunNowNeedsTheAgentOnline(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	e := newEnv(t)
	seen := time.Now().Add(-time.Hour)
	agent := models.NewAgent(e.org.UID, "@office", "umbrel", "ed", "age1", "fp")
	agent.LastSeenAt = &seen
	_, err := e.db.DB().NewInsert().Model(agent).Exec(ctx)
	r.NoError(err)

	check := models.NewCheck(e.org.UID, "web", "docker")
	check.Regions = []string{"@office"}
	check.AgentUID = &agent.UID
	r.NoError(e.db.CreateCheck(ctx, check))

	router := httpx.New()
	router.NewGroup("/orgs/:org").POST(
		"/checks/:checkUid/run", checkrunnow.NewHandler(e.svc, &config.Config{}).RunNow)

	run := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost,
			"/orgs/"+e.org.Slug+"/checks/"+check.UID+"/run", nil))

		return rec
	}

	rec := run()
	r.Equal(http.StatusConflict, rec.Code, rec.Body.String())
	r.Contains(rec.Body.String(), `which is offline`)

	r.NoError(e.db.UpdateAgentLastSeen(ctx, agent.UID, time.Now()))

	rec = run()
	r.Less(rec.Code, http.StatusBadRequest, rec.Body.String())
}
