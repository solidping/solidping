package discovery_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkpterodactyl"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/listingtask"
	"github.com/fclairamb/solidping/server/internal/workertasks"
)

// Rows of the server these tests list.
const (
	lobbyServer = "uuid:lobby/server"
	lobbyGame   = "uuid:lobby/game"
)

// panel creates a check on a game panel, with these discovery settings.
func (f *autoFixture) panel(url string, settings map[string]any) *models.Check {
	f.t.Helper()

	created, err := f.checks.CreateCheck(checks.WithDiscoveryEditor(f.t.Context(), true), f.org.Slug,
		checks.CreateCheckRequest{
			Name: "Panel", Slug: "panel", Type: "pterodactyl",
			Config: map[string]any{"url": url, "apiKey": "ptlc_first", "allServers": true, "discovery": settings},
		})
	require.NoError(f.t, err)

	return f.check(created.UID)
}

// gameServer is a Minecraft server a panel lists with this status.
func gameServer(name, status string) checkerdef.Finding {
	return checkerdef.Finding{Key: "uuid:" + name, Label: name, Facts: map[string]any{
		"identifier": name, "name": name, "node": "node-1", "egg": "Paper", "status": status, "suspended": false,
		"sftpHost": "node1.acme.com", "gameIp": "203.0.113.10", "gamePort": 25565,
	}}
}

// The life of the checks of a game server: created by the first listing that
// sees it ready, paused when it is deleted, resumed when it is back.
//
//nolint:paralleltest // one listing server per process
func TestAutoCreateGameServer(t *testing.T) {
	r := require.New(t)
	ctx := t.Context()
	f := newAutoFixture(t, nil)
	source := f.panel("https://panel.acme.com", map[string]any{"autoCreate": "all", "goneAfter": 2})

	f.list(source, gameServer("lobby", ""), gameServer("arena", "installing"))
	r.ElementsMatch([]string{lobbyServer, lobbyGame}, f.createdKeys(source), "at the first listing, once ready")

	check := f.promoted(source, lobbyServer)
	r.Equal("pterodactyl", check.Type)
	r.Equal("lobby", check.Config["server"])
	r.NotContains(check.Config, "allServers")
	r.NotNil(check.ConfigPrivateKeys)
	r.Contains(*check.ConfigPrivateKeys, "apiKey", "the key of the panel")

	labels, err := f.db.GetLabelsForCheck(ctx, check.UID)
	r.NoError(err)

	values := map[string]string{}
	for _, label := range labels {
		values[label.Key] = label.Value
	}

	r.Equal("true", values["auto-discovery"])
	r.Equal(source.UID, values["discovery-source"])

	edge, err := f.db.FindCheckDependencyEdge(ctx, source.UID, check.UID)
	r.NoError(err)
	r.NotNil(edge)

	edge, err = f.db.FindCheckDependencyEdge(ctx, source.UID, f.promoted(source, lobbyGame).UID)
	r.ErrorIs(err, sql.ErrNoRows)
	r.Nil(edge, "players reach the game whatever the panel does")

	// The second server finished installing. The first one is suspended: it
	// keeps its checks.
	suspended := gameServer("lobby", "suspended")
	f.list(source, suspended, gameServer("arena", ""))
	r.Len(f.createdKeys(source), 4)
	r.True(f.promoted(source, lobbyServer).Enabled)

	f.list(source, gameServer("arena", ""))
	r.True(f.promoted(source, lobbyServer).Enabled, "one miss")

	f.list(source, gameServer("arena", ""))
	r.False(f.promoted(source, lobbyServer).Enabled)
	r.False(f.promoted(source, lobbyGame).Enabled)
	r.True(f.promoted(source, "uuid:arena/server").Enabled)
	r.Equal("discovery: removed from its source", f.lastReason(check.UID))

	f.list(source, gameServer("lobby", ""), gameServer("arena", ""))
	r.True(f.promoted(source, lobbyServer).Enabled)
	r.Equal("discovery: listed again by its source", f.lastReason(check.UID))
}

// lastReason is the reason of the last version of a check.
func (f *autoFixture) lastReason(checkUID string) string {
	f.t.Helper()

	version := new(models.CheckVersion)
	require.NoError(f.t, f.db.DB().NewSelect().Model(version).Where("check_uid = ?", checkUID).
		Order("version DESC").Limit(1).Scan(f.t.Context()))
	require.NotNil(f.t, version.Reason)

	return *version.Reason
}

//nolint:paralleltest // one listing server per process
func TestAutoCreateGameServerTurnedOnWithAnUnchangedListing(t *testing.T) {
	r := require.New(t)
	f := newAutoFixture(t, nil)
	source := f.panel("https://panel.acme.com", map[string]any{})

	f.list(source, gameServer("lobby", ""))
	r.Empty(f.createdKeys(source))

	config := map[string]any{
		"url": "https://panel.acme.com", "allServers": true, "discovery": map[string]any{"autoCreate": "all"},
	}
	_, err := f.checks.UpdateCheck(checks.WithDiscoveryEditor(t.Context(), true), f.org.Slug, source.UID,
		&checks.UpdateCheckRequest{Config: &config})
	r.NoError(err)

	f.list(source, gameServer("lobby", ""))
	r.Len(f.createdKeys(source), 2)
}

// taskReporter hands what a worker reports straight to the task service.
type taskReporter struct {
	tasks       *workertasks.Service
	uid, worker string
}

func (*taskReporter) Heartbeat(context.Context) error { return nil }

func (p *taskReporter) Step(ctx context.Context, req workertasks.StepRequest) error {
	return p.tasks.Step(ctx, p.uid, p.worker, req)
}

func (p *taskReporter) Finish(ctx context.Context, body json.RawMessage) error {
	return p.tasks.Finish(ctx, p.uid, p.worker, body)
}

func (p *taskReporter) Fail(ctx context.Context, errorCode string) error {
	return p.tasks.FailSlice(ctx, p.uid, p.worker, errorCode)
}

// listForReal runs one periodic listing with the checker, against a panel.
func (f *autoFixture) listForReal(source *models.Check, panelURL string) {
	f.t.Helper()

	r := require.New(f.t)
	ctx := f.t.Context()

	_, err := f.listings.RunNow(ctx, f.check(source.UID), "")
	r.NoError(err)

	task := new(models.WorkerTask)
	r.NoError(f.db.DB().NewSelect().Model(task).Where("check_uid = ?", source.UID).Scan(ctx))
	task.Payload["manual"] = false
	_, err = f.db.DB().NewUpdate().Model(task).Column("payload").WherePK().Exec(ctx)
	r.NoError(err)

	executor := listingtask.NewExecutor(
		func(checkerdef.CheckType) (checkerdef.Checker, bool) {
			return &checkpterodactyl.PterodactylChecker{}, true
		},
		func(context.Context, *models.CheckJob) (checkerdef.Config, []string, error) {
			return &checkpterodactyl.PterodactylConfig{URL: panelURL, APIKey: "ptlc_first", AllServers: true}, nil, nil
		})
	worker := &workertasks.WorkerIdentity{UID: uuid.NewString(), Kinds: []string{listingtask.Kind}, Region: task.Region}

	// A failed slice is tried again until the task has no attempt left.
	for range 10 {
		claim, claimErr := f.tasks.Claim(ctx, worker)
		r.NoError(claimErr)

		if claim == nil {
			_, err = f.db.DB().NewUpdate().Model((*models.WorkerTask)(nil)).Set("not_before = created_at").
				Where("uid = ?", task.UID).Exec(ctx)
			r.NoError(err)

			continue
		}

		r.NoError(executor.Run(ctx, claim, &taskReporter{tasks: f.tasks, uid: claim.UID, worker: worker.UID}))

		if left, countErr := f.db.DB().NewSelect().Model((*models.WorkerTask)(nil)).
			Where("uid = ?", task.UID).Count(ctx); countErr == nil && left == 0 {
			return
		}
	}

	f.t.Fatal("the listing did not end")
}

// A key that lost its administrator rights gets an empty list, not an error:
// read as a listing, it would pause every check at once.
//
//nolint:paralleltest // one listing server per process
func TestAutoCreateNotAdministratorPausesNothing(t *testing.T) {
	r := require.New(t)

	admin := true
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body := `{"object":"list","data":[],"meta":{"pagination":{"total":0,"current_page":1,"total_pages":1}}}`
		if req.URL.Path == "/api/client/account" {
			body = `{"object":"user","attributes":{"admin":false}}`
			if admin {
				body = `{"object":"user","attributes":{"admin":true}}`
			}
		}

		_, _ = w.Write([]byte(body))
	}))
	defer panel.Close()

	f := newAutoFixture(t, nil)
	source := f.panel(panel.URL, map[string]any{"autoCreate": "all", "goneAfter": 1})
	f.list(source, gameServer("lobby", ""))
	r.Len(f.createdKeys(source), 2)

	admin = false

	f.listForReal(source, panel.URL)
	r.Equal(models.ListingErrorListFailed, f.stateError(source))

	row := f.rows(source)[lobbyServer]
	r.Zero(row.MissedListings)
	r.Nil(row.MissingSince)
	r.True(f.promoted(source, lobbyServer).Enabled)

	// Positive control: the same empty list from an administrator counts.
	admin = true

	f.listForReal(source, panel.URL)
	r.False(f.promoted(source, lobbyServer).Enabled)
}
