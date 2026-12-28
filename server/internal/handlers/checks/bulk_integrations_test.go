package checks_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

// integration creates an integration of the given org.
func (w *placementWorld) integration(t *testing.T, orgUID string, kind models.ConnectionType, name string) string {
	t.Helper()

	conn := models.NewIntegration(orgUID, kind, name)
	require.NoError(t, w.db.CreateChannel(t.Context(), conn))

	return conn.UID
}

// boundTo lists the integrations bound to a check.
func (w *placementWorld) boundTo(ctx context.Context, t *testing.T, checkUID string) []string {
	t.Helper()

	conns, err := w.db.ListCheckConnectionsWithSettings(ctx, checkUID)
	require.NoError(t, err)

	uids := make([]string, 0, len(conns))
	for _, conn := range conns {
		uids = append(uids, conn.ConnectionUID)
	}

	return uids
}

func integrationsChange(op string, uids ...string) string {
	return `{"integrations": {"` + op + `": ["` + strings.Join(uids, `","`) + `"]}}`
}

// TestBulkUpdateAddsAndRemovesIntegrations: relative add / remove, per-check
// settings kept, unchanged checks told apart (spec 2026-12-28-03).
func TestBulkUpdateAddsAndRemovesIntegrations(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")

	mail := w.integration(t, w.org.UID, models.ConnectionTypeEmail, "mail")
	teams := w.integration(t, w.org.UID, models.ConnectionTypeMSTeams, "teams")

	first := w.create(t, checks.CreateCheckRequest{})
	second := w.create(t, checks.CreateCheckRequest{})

	r.NoError(w.db.ChangeCheckConnections(ctx, &models.Check{UID: first.UID, OrganizationUID: w.org.UID},
		[]string{mail}, nil))

	settings := models.JSONMap{"conversation": "acme-ops"}
	r.NoError(w.db.UpdateCheckConnection(ctx, first.UID, mail, &models.CheckConnectionUpdate{Settings: &settings}))

	uids := []string{first.UID, second.UID, missingCheckUID}

	// A dry run gives the answer of the real run and writes nothing.
	dry, err := w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(uids, integrationsChange("add", mail), true))
	r.NoError(err)
	r.Len(dry.Data, 1)
	r.Equal(second.UID, dry.Data[0].UID)
	r.Equal(checks.BulkUpdateSkipUnchanged, skipReasons(dry)[first.UID])
	r.Equal(checks.BulkUpdateSkipNotFound, skipReasons(dry)[missingCheckUID])
	r.Empty(w.boundTo(ctx, t, second.UID))

	resp, err := w.svc.BulkUpdateChecks(ctx, w.org.Slug,
		bulkRequest(uids, integrationsChange("add", mail, teams, teams), false))
	r.NoError(err)
	r.Len(resp.Data, 2, "the first check still lacked teams")
	r.ElementsMatch([]string{mail, teams}, w.boundTo(ctx, t, first.UID))
	r.ElementsMatch([]string{mail, teams}, w.boundTo(ctx, t, second.UID))

	kept, err := w.db.GetCheckConnection(ctx, first.UID, mail)
	r.NoError(err)
	r.NotNil(kept.Settings, "the per-check override survives")
	r.Equal("acme-ops", (*kept.Settings)["conversation"])

	resp, err = w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(
		[]string{first.UID, second.UID}, integrationsChange("remove", teams), false))
	r.NoError(err)
	r.Len(resp.Data, 2)
	r.Equal([]string{mail}, w.boundTo(ctx, t, first.UID), "the other binding stays")

	resp, err = w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(
		[]string{first.UID}, integrationsChange("remove", teams), false))
	r.NoError(err)
	r.Empty(resp.Data)
	r.Equal(checks.BulkUpdateSkipUnchanged, skipReasons(resp)[first.UID])

	// Add and remove in one request.
	resp, err = w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(
		[]string{second.UID}, `{"integrations": {"add": ["`+teams+`"], "remove": ["`+mail+`"]}}`, false))
	r.NoError(err)
	r.Len(resp.Data, 1)
	r.Equal([]string{teams}, w.boundTo(ctx, t, second.UID))
}

// TestBulkUpdateRefusesBadIntegrationChanges: every 400 of spec 2026-12-28-03.
func TestBulkUpdateRefusesBadIntegrationChanges(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	check := w.create(t, checks.CreateCheckRequest{})

	mail := w.integration(t, w.org.UID, models.ConnectionTypeEmail, "mail")
	source := w.integration(t, w.org.UID, models.ConnectionTypeFreebox, "box")
	deleted := w.integration(t, w.org.UID, models.ConnectionTypeEmail, "gone")
	require.NoError(t, w.db.DeleteChannel(ctx, deleted))

	otherOrg := models.NewOrganization("other-org", "Other Org")
	require.NoError(t, w.db.CreateOrganization(ctx, otherOrg))

	foreign := w.integration(t, otherOrg.UID, models.ConnectionTypeEmail, "theirs")

	tooMany := make([]string, checks.MaxBulkIntegrations+1)
	for idx := range tooMany {
		tooMany[idx] = mail
	}

	unknown := uuid.NewString()

	cases := map[string]struct{ changes, message string }{
		"empty object":       {`{"integrations": {}}`, "at least one integration"},
		"empty lists":        {`{"integrations": {"add": [], "remove": []}}`, "at least one integration"},
		"null":               {`{"integrations": null}`, "at least one integration"},
		"not an object":      {`{"integrations": []}`, "invalid"},
		"unknown key":        {`{"integrations": {"set": ["` + mail + `"]}}`, "unknown field"},
		"same in both":       {`{"integrations": {"add": ["` + mail + `"], "remove": ["` + mail + `"]}}`, "both added"},
		"too many":           {integrationsChange("add", tooMany...), "at most 100"},
		"unknown":            {integrationsChange("add", unknown), "unknown integration"},
		"not a uuid":         {integrationsChange("remove", "nope"), "unknown integration"},
		"deleted":            {integrationsChange("add", deleted), "unknown integration"},
		"another org":        {integrationsChange("add", foreign), "unknown integration"},
		"another org remove": {integrationsChange("remove", foreign), "unknown integration"},
		"cannot notify":      {integrationsChange("add", source), "cannot send notifications"},
		"with another change": {
			`{"enabled": false, "integrations": {"add": ["` + mail + `"]}}`, "cannot be combined",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			_, err := w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest([]string{check.UID}, tc.changes, false))
			r.Error(err)
			r.True(checks.IsBulkUpdateRequestError(err), "a 400, got %v", err)
			r.Contains(err.Error(), tc.message)
			r.Empty(w.boundTo(ctx, t, check.UID))
		})
	}
}

// TestBulkUpdateRemovesAnIntegrationThatCannotNotify: cleaning up an old
// binding is allowed, and a disabled integration can be added.
func TestBulkUpdateRemovesAnIntegrationThatCannotNotify(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	check := w.create(t, checks.CreateCheckRequest{})

	source := w.integration(t, w.org.UID, models.ConnectionTypeFreebox, "box")
	r.NoError(w.db.CreateCheckConnection(ctx, models.NewCheckConnection(check.UID, source, w.org.UID)))

	off := models.NewIntegration(w.org.UID, models.ConnectionTypeEmail, "off")
	off.Enabled = false
	r.NoError(w.db.CreateChannel(ctx, off))

	resp, err := w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(
		[]string{check.UID}, `{"integrations": {"add": ["`+off.UID+`"], "remove": ["`+source+`"]}}`, false))
	r.NoError(err)
	r.Len(resp.Data, 1)
	r.Equal([]string{off.UID}, w.boundTo(ctx, t, check.UID))
}

// TestBulkIntegrationsPerCheck: a foreign check is not_found and gets no
// binding, a demo caller's foreign check is read_only, and a check whose
// stored config no longer validates still gets its integration.
func TestBulkIntegrationsPerCheck(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	w := newPlacementWorld(t, 0, "gravelines", "paris")
	check := w.create(t, checks.CreateCheckRequest{})
	mail := w.integration(t, w.org.UID, models.ConnectionTypeEmail, "mail")

	otherOrg := models.NewOrganization("other-org", "Other Org")
	r.NoError(w.db.CreateOrganization(ctx, otherOrg))

	foreign := models.NewCheck(otherOrg.UID, "theirs", "http")
	r.NoError(w.db.CreateCheck(ctx, foreign))

	resp, err := w.svc.BulkUpdateChecks(demoCtx("visitor-1"), w.org.Slug, bulkRequest(
		[]string{check.UID, foreign.UID}, integrationsChange("add", mail), false))
	r.NoError(err)
	r.Empty(resp.Data)
	r.Equal(checks.BulkUpdateSkipReadOnly, skipReasons(resp)[check.UID])
	r.Equal(checks.BulkUpdateSkipNotFound, skipReasons(resp)[foreign.UID])
	r.Empty(w.boundTo(ctx, t, check.UID))
	r.Empty(w.boundTo(ctx, t, foreign.UID))

	_, err = w.db.DB().ExecContext(ctx, `UPDATE checks SET config = '{}' WHERE uid = ?`, check.UID)
	r.NoError(err)

	resp, err = w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(
		[]string{check.UID}, integrationsChange("add", mail), false))
	r.NoError(err)
	r.Len(resp.Data, 1)
	r.Equal([]string{mail}, w.boundTo(ctx, t, check.UID))
}

// TestBulkIntegrationsStorageFailures: a failed load fails the request with a
// server error, a failed write is reported on its check.
func TestBulkIntegrationsStorageFailures(t *testing.T) {
	t.Parallel()

	for name, stmt := range map[string]string{
		"integrations": "DROP TABLE integrations",
		"bindings":     "DROP TABLE check_channels",
		"write":        "DROP INDEX check_channels_check_integration_idx",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx := t.Context()
			w := newPlacementWorld(t, 0, "gravelines", "paris")
			check := w.create(t, checks.CreateCheckRequest{})
			mail := w.integration(t, w.org.UID, models.ConnectionTypeEmail, "mail")

			_, err := w.db.DB().ExecContext(ctx, stmt)
			r.NoError(err)

			resp, err := w.svc.BulkUpdateChecks(ctx, w.org.Slug, bulkRequest(
				[]string{check.UID}, integrationsChange("add", mail), false))

			if name != "write" {
				r.Error(err)
				r.False(checks.IsBulkUpdateRequestError(err), "a 500, not a 400")

				return
			}

			r.NoError(err)
			r.Empty(resp.Data)
			r.Equal(checks.BulkUpdateSkipError, skipReasons(resp)[check.UID])
			r.Equal("internal error", resp.Skipped[0].Message)
		})
	}
}

// TestBulkIntegrationsOverHTTP: the request errors are a 400 on the route.
func TestBulkIntegrationsOverHTTP(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	router := newFullChecksRouter(t)

	rec := checksCall(t, router, http.MethodPatch, "/orgs/acme/checks",
		`{"checkUids":["`+uuid.NewString()+`"],"changes":{"integrations":{"add":["`+uuid.NewString()+`"]}}}`)
	r.Equal(http.StatusBadRequest, rec.Code, rec.Body.String())
	r.Contains(rec.Body.String(), "unknown integration")
}
