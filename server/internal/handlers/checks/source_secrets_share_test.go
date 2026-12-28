package checks_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/teamaccess"
)

const (
	panelURL  = "https://panel.acme.com"
	firstKey  = "ptlc_first"
	secondKey = "ptlc_second"
)

// panelFixture is a panel check and the checks promoted from its servers.
type panelFixture struct {
	t      *testing.T
	svc    *checks.Service
	db     db.Service
	creds  credentials.Service
	org    *models.Organization
	source *models.Check
}

func newPanelFixture(t *testing.T) *panelFixture {
	t.Helper()

	f := &panelFixture{t: t}
	f.svc, f.db, f.creds, f.org = setupEncryptedChecksServiceCreds(t)
	f.source = f.create("panel", map[string]any{"url": panelURL, "apiKey": firstKey}, nil)

	return f
}

func (f *panelFixture) create(slug string, config map[string]any, labels map[string]string) *models.Check {
	f.t.Helper()

	created, err := f.svc.CreateCheck(f.t.Context(), f.org.Slug, checks.CreateCheckRequest{
		Name: slug, Slug: slug, Type: "pterodactyl", Config: config, Labels: labels,
	})
	require.NoError(f.t, err)

	return f.get(created.UID)
}

func (f *panelFixture) get(uid string) *models.Check {
	f.t.Helper()

	check, err := f.db.GetCheck(f.t.Context(), f.org.UID, uid)
	require.NoError(f.t, err)

	return check
}

// server creates the check of a server of the panel, with the row it was
// promoted from.
func (f *panelFixture) server(slug, url, key string, automatic bool, labels map[string]string) *models.Check {
	f.t.Helper()

	check := f.create(slug, map[string]any{"url": url, "server": slug, "apiKey": key}, labels)

	row := models.NewDiscoveredCheck(f.org.UID, "", models.DiscoverySource("pterodactyl"), "uuid:"+slug,
		slug, slug, slug, "pterodactyl", json.RawMessage(`{}`), json.RawMessage(`{}`), "")
	row.SourceCheckUID = &f.source.UID
	row.ItemKey = "server"
	row.PromotedToCheckUID = &check.UID
	row.Applied = map[string]any{"name": slug}

	if automatic {
		row.Applied["enabled"] = true
	}

	_, err := f.db.DB().NewInsert().Model(row).Exec(f.t.Context())
	require.NoError(f.t, err)

	return check
}

func (f *panelFixture) key(check *models.Check) any {
	f.t.Helper()

	return decryptPrivate(f.t, f.creds, f.get(check.UID))["apiKey"]
}

func (f *panelFixture) save(ctx context.Context, config map[string]any) {
	f.t.Helper()

	_, err := f.svc.UpdateCheck(ctx, f.org.Slug, f.source.UID, &checks.UpdateCheckRequest{Config: &config})
	require.NoError(f.t, err)
}

func (f *panelFixture) versions(check *models.Check) int {
	f.t.Helper()

	count, err := f.db.DB().NewSelect().Model((*models.CheckVersion)(nil)).Where("check_uid = ?", check.UID).
		Count(f.t.Context())
	require.NoError(f.t, err)

	return count
}

// A new key on the panel check reaches the checks discovery created, and only
// those that still hold the previous one, on the same panel.
func TestChangedSecretReachesAutomaticChecks(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newPanelFixture(t)

	lobby := f.server("lobby", panelURL, firstKey, true, nil)
	arena := f.server("arena", panelURL, firstKey, true, nil)
	ownKey := f.server("own-key", panelURL, "ptlc_mine", true, nil)
	byHand := f.server("by-hand", panelURL, firstKey, false, nil)
	managed := f.server("managed", panelURL, firstKey, true, map[string]string{checks.ManagedLabelKey: "acme"})
	elsewhere := f.server("elsewhere", "https://other.acme.com", firstKey, true, nil)
	deleted := f.server("deleted", panelURL, firstKey, true, nil)
	r.NoError(f.svc.DeleteCheck(t.Context(), f.org.Slug, deleted.UID))

	// A save that keeps the key changes nothing.
	f.save(t.Context(), map[string]any{"url": panelURL, "timeout": "5s"})
	r.Equal(firstKey, f.key(lobby))

	f.save(t.Context(), map[string]any{"url": panelURL, "apiKey": secondKey})
	r.Equal(secondKey, f.key(f.source))

	for _, check := range []*models.Check{lobby, arena} {
		r.Equal(secondKey, f.key(check))
		r.Equal(check.Config, f.get(check.UID).Config, "nothing else changed")

		// The history holds no secret: a new key alone is not a version.
		r.Equal(1, f.versions(check))
	}

	r.Equal("ptlc_mine", f.key(ownKey), "a person set another key")
	r.Equal(firstKey, f.key(byHand))
	r.Equal(firstKey, f.key(managed))
	r.Equal(firstKey, f.key(elsewhere), "a key never goes to another panel")
}

// The URL changed in the same save: the new key belongs to another panel.
func TestChangedSecretWithAnotherTarget(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newPanelFixture(t)
	lobby := f.server("lobby", panelURL, firstKey, true, nil)
	moved := f.server("moved", "https://new.acme.com", firstKey, true, nil)

	f.save(t.Context(), map[string]any{"url": "https://new.acme.com", "apiKey": secondKey})
	r.Equal(firstKey, f.key(lobby))
	r.Equal(firstKey, f.key(moved))
}

// A caller limited to the group of the panel still renews the key everywhere:
// the update of the other checks is the system's.
func TestChangedSecretOutsideTheCallersGroups(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newPanelFixture(t)
	lobby := f.server("lobby", panelURL, firstKey, true, nil)

	group := models.NewCheckGroup(f.org.UID, "Panels", "panels")
	r.NoError(f.db.CreateCheckGroup(t.Context(), group))
	_, err := f.svc.UpdateCheck(t.Context(), f.org.Slug, f.source.UID,
		&checks.UpdateCheckRequest{CheckGroupUID: &group.UID})
	r.NoError(err)

	scope := teamaccess.ForLinkedGroups([]*models.CheckGroup{group}, []string{group.UID})
	f.save(teamaccess.WithScope(t.Context(), scope), map[string]any{"url": panelURL, "apiKey": secondKey})
	r.Equal(secondKey, f.key(lobby))
}

// A check that cannot be updated does not fail the save of the panel check,
// nor stop the others. A sealed key is never touched.
func TestChangedSecretFailureOnOneCheck(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	f := newPanelFixture(t)

	broken := f.server("a-broken", panelURL, firstKey, true, nil)
	invalid := f.server("b-invalid", panelURL, firstKey, true, nil)
	sealed := f.server("c-sealed", panelURL, firstKey, true, nil)
	lobby := f.server("d-lobby", panelURL, firstKey, true, nil)

	set := func(check *models.Check, column string, value any) {
		_, err := f.db.DB().NewUpdate().Model((*models.Check)(nil)).Set(column+" = ?", value).
			Where("uid = ?", check.UID).Exec(ctx)
		r.NoError(err)
	}

	set(broken, "config_private", "not an envelope")
	set(invalid, "config", models.JSONMap{"url": panelURL, "server": "../x"})
	set(sealed, "config_private", nil)

	f.save(ctx, map[string]any{"url": panelURL, "apiKey": secondKey})
	r.Equal(secondKey, f.key(f.source))
	r.Equal(secondKey, f.key(lobby))
	r.Equal(firstKey, f.key(invalid))
	r.Nil(f.get(sealed.UID).ConfigPrivate)
	r.Equal("not an envelope", *f.get(broken.UID).ConfigPrivate)
}

// A key sealed for the agents of a private location cannot be read, so it is
// neither lent nor shared.
func TestChangedSecretOfASealedSource(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newPanelFixture(t)
	lobby := f.server("lobby", panelURL, firstKey, true, nil)
	enrollSealAgent(t, f.db, f.org.UID, "dc1-agent")

	regions := []string{sealTestRegion}
	config := map[string]any{"url": panelURL, "apiKey": secondKey}
	_, err := f.svc.UpdateCheck(t.Context(), f.org.Slug, f.source.UID,
		&checks.UpdateCheckRequest{Config: &config, Regions: &regions})
	r.NoError(err)
	r.Nil(f.get(f.source.UID).ConfigPrivate, "a private location only gets a sealed copy")
	r.Equal(firstKey, f.key(lobby))

	promoted := map[string]any{"url": panelURL, "server": "lobby"}
	r.ErrorIs(f.svc.InheritSourceSecrets(t.Context(), f.org.UID, f.source.UID, "pterodactyl", promoted),
		checks.ErrSourceSecretsSealed)
}

// Discovery cannot say which checks it created: the panel check is still saved.
func TestChangedSecretWithoutDiscoveryRows(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newPanelFixture(t)

	_, err := f.db.DB().ExecContext(t.Context(), "DROP TABLE discovered_checks")
	r.NoError(err)

	f.save(t.Context(), map[string]any{"url": panelURL, "apiKey": secondKey})
	r.Equal(secondKey, f.key(f.source))
}
