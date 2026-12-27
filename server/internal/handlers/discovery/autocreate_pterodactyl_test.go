package discovery_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

// panel creates a check on a panel that lists its servers.
func (f *autoFixture) panel(settings map[string]any) *models.Check {
	f.t.Helper()

	created, err := f.checks.CreateCheck(checks.WithDiscoveryEditor(f.t.Context(), true), f.org.Slug,
		checks.CreateCheckRequest{
			Name: "Panel", Slug: "panel", Type: "pterodactyl",
			Config: map[string]any{
				"url": "https://panel.acme.com", "apiKey": "ptlc_secret", "discovery": settings,
			},
		})
	require.NoError(f.t, err)

	return f.check(created.UID)
}

// gameServer is a Minecraft server of a panel, in this status ("" once ready).
func gameServer(identifier, name, status string) checkerdef.Finding {
	return checkerdef.Finding{Key: "uuid:" + identifier, Label: name, Facts: map[string]any{
		"identifier": identifier, "name": name, "egg": "Paper", "status": status, "suspended": false,
		"gameIp": "203.0.113.10", "gamePort": 25565,
	}}
}

// The servers of a panel get their checks at the second listing, with the key
// of the panel, once installed.
//
//nolint:paralleltest // the listings reach the last server registered
func TestAutoCreateFromAPanel(t *testing.T) {
	r := require.New(t)
	f := newAutoFixture(t, nil)
	source := f.panel(map[string]any{"autoCreate": "all"})
	ready, installing := gameServer("1a2b3c4d", "Survival", ""), gameServer("5e6f7a8b", "Creative", "installing")

	f.list(source, ready, installing)
	r.Empty(f.createdKeys(source), "listed once")

	f.list(source, ready, installing)
	r.ElementsMatch([]string{"uuid:1a2b3c4d/server", "uuid:1a2b3c4d/game"}, f.createdKeys(source))

	server := f.promoted(source, "uuid:1a2b3c4d/server")
	r.Equal("pterodactyl", server.Type)
	r.Equal("1a2b3c4d", server.Config["server"])
	r.NotContains(server.Config, "apiKey", "stored apart from the config")
	r.NotNil(server.ConfigPrivateKeys)
	r.Contains(*server.ConfigPrivateKeys, "apiKey")
	r.Equal("minecraft", f.promoted(source, "uuid:1a2b3c4d/game").Type)

	f.list(source, ready, gameServer("5e6f7a8b", "Creative", ""))
	r.Len(f.createdKeys(source), 4, "installed since")
}

// Without autoCreate, a panel only suggests (positive control: the test above).
//
//nolint:paralleltest // the listings reach the last server registered
func TestPanelOnlySuggestsByDefault(t *testing.T) {
	r := require.New(t)
	f := newAutoFixture(t, nil)
	source := f.panel(map[string]any{})

	for range 3 {
		f.list(source, gameServer("1a2b3c4d", "Survival", ""))
	}

	r.Len(f.rows(source), 2)
	r.Empty(f.createdKeys(source))
}

// The checks of a server deleted from the panel are paused, and resumed when it
// is back. The Client API always lists the stopped servers, so an agent that
// does not say it needs no upgrade.
//
//nolint:paralleltest // the listings reach the last server registered
func TestServerRemovedFromAPanel(t *testing.T) {
	r := require.New(t)
	f := newAutoFixture(t, nil)
	source := f.panel(map[string]any{"autoCreate": "all", "goneAfter": 2})
	survival, creative := gameServer("1a2b3c4d", "Survival", ""), gameServer("5e6f7a8b", "Creative", "")

	run := func(items ...checkerdef.Finding) {
		f.run(source, listing{items: items, oldAgent: true})
	}

	run(survival, creative)
	run(survival, creative)
	r.Empty(f.stateError(source))

	run(creative)
	r.True(f.promoted(source, "uuid:1a2b3c4d/server").Enabled, "one miss")

	run(creative)

	for _, item := range []string{"server", "game"} {
		check := f.promoted(source, "uuid:1a2b3c4d/"+item)
		r.False(check.Enabled, item)

		version := new(models.CheckVersion)
		r.NoError(f.db.DB().NewSelect().Model(version).Where("check_uid = ?", check.UID).
			Order("version DESC").Limit(1).Scan(t.Context()))
		r.Equal("discovery: server removed", *version.Reason)
	}

	r.True(f.promoted(source, "uuid:5e6f7a8b/server").Enabled)

	run(survival, creative)
	r.True(f.promoted(source, "uuid:1a2b3c4d/server").Enabled, "back")
	r.True(f.promoted(source, "uuid:1a2b3c4d/game").Enabled, "back")
}
