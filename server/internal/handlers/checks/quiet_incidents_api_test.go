package checks_test

// The `quietIncidents` toggle over the API (issue #1826): create (absent -> false,
// explicit true -> true), PATCH (omitted leaves it, explicit false clears),
// upsert create/update, clone, and the export/import round trips (canonical
// v1 always carries it; v2 omits it when false).

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

func quietBaseReq(slug string) checks.CreateCheckRequest {
	return checks.CreateCheckRequest{
		Name: slug, Slug: slug, Type: "http",
		Config:  map[string]any{"url": "https://acme.com/" + slug},
		Regions: []string{"default"},
	}
}

func quietUpsertReq(slug string) checks.UpsertCheckRequest {
	return checks.UpsertCheckRequest{
		Name: slug, Type: "http",
		Config:  map[string]any{"url": "https://acme.com/" + slug},
		Regions: []string{"default"},
		Enabled: boolPtr(true),
	}
}

// TestQuietIncidentsCreateDefaultsFalse pins the always-present wire field: a check
// created without `quietIncidents` answers quietIncidents:false (not omitted) and stores
// false.
func TestQuietIncidentsCreateDefaultsFalse(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, org := setupApplyService(t, true)
	ctx := t.Context()

	created, err := svc.CreateCheck(ctx, org.Slug, quietBaseReq("plain"))
	r.NoError(err)
	r.False(created.QuietIncidents, "absent quietIncidents must answer false, not be omitted")

	stored, err := dbSvc.GetCheckByUidOrSlug(ctx, org.UID, "plain")
	r.NoError(err)
	r.False(stored.QuietIncidents)
}

// TestQuietIncidentsCreateTrueAndPatch covers create-with-true and the three PATCH
// shapes: true sets it, explicit false clears it, omitted leaves it alone.
func TestQuietIncidentsCreateTrueAndPatch(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	created, err := svc.CreateCheck(ctx, org.Slug, func() checks.CreateCheckRequest {
		req := quietBaseReq("flipped")
		req.QuietIncidents = boolPtr(true)
		return req
	}())
	r.NoError(err)
	r.True(created.QuietIncidents)

	// PATCH omitted: unchanged.
	updated, err := svc.UpdateCheck(ctx, org.Slug, "flipped", &checks.UpdateCheckRequest{
		Name: strPtr("Flipped renamed"),
	})
	r.NoError(err)
	r.True(updated.QuietIncidents, "PATCH without quietIncidents must leave the toggle alone")

	// PATCH explicit false: clears.
	updated, err = svc.UpdateCheck(ctx, org.Slug, "flipped", &checks.UpdateCheckRequest{
		QuietIncidents: boolPtr(false),
	})
	r.NoError(err)
	r.False(updated.QuietIncidents, "an explicit false must clear the toggle")

	// PATCH true again.
	updated, err = svc.UpdateCheck(ctx, org.Slug, "flipped", &checks.UpdateCheckRequest{
		QuietIncidents: boolPtr(true),
	})
	r.NoError(err)
	r.True(updated.QuietIncidents)
}

// TestQuietIncidentsUpsert covers both PUT-by-slug branches: create carries the
// flag, update forwards it.
func TestQuietIncidentsUpsert(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	created := quietUpsertReq("upserted")
	created.QuietIncidents = boolPtr(true)
	check, createdFlag, err := svc.UpsertCheck(ctx, org.Slug, "upserted", &created)
	r.NoError(err)
	r.True(createdFlag)
	r.True(check.QuietIncidents, "upsert create must forward quietIncidents")

	updated := quietUpsertReq("upserted")
	updated.QuietIncidents = boolPtr(false)
	check, createdFlag, err = svc.UpsertCheck(ctx, org.Slug, "upserted", &updated)
	r.NoError(err)
	r.False(createdFlag)
	r.False(check.QuietIncidents, "upsert update must forward quietIncidents (explicit false clears)")

	omitted := quietUpsertReq("upserted")
	omitted.QuietIncidents = nil
	check, _, err = svc.UpsertCheck(ctx, org.Slug, "upserted", &omitted)
	r.NoError(err)
	r.False(check.QuietIncidents, "omitted quietIncidents stays untouched (still false)")
}

// TestQuietIncidentsClonePreserved pins the clone contract: the clone of a
// quiet check is quiet.
func TestQuietIncidentsClonePreserved(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	req := quietBaseReq("source")
	req.QuietIncidents = boolPtr(true)
	_, err := svc.CreateCheck(ctx, org.Slug, req)
	r.NoError(err)

	clone, err := svc.CloneCheck(ctx, org.Slug, "source", &checks.CloneCheckRequest{})
	r.NoError(err)
	r.True(clone.QuietIncidents, "clone must copy the quietIncidents flag")
}

// TestQuietIncidentsExportV1AlwaysPresent pins the canonical v1 contract: quietIncidents
// is a plain always-present bool on ExportCheck, so a re-import of an
// explicit false survives as false, not "unset".
func TestQuietIncidentsExportV1AlwaysPresent(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	_, err := svc.CreateCheck(ctx, org.Slug, quietBaseReq("plain"))
	r.NoError(err)

	flipped := quietBaseReq("flipped")
	flipped.QuietIncidents = boolPtr(true)
	_, err = svc.CreateCheck(ctx, org.Slug, flipped)
	r.NoError(err)

	doc, err := svc.ExportChecks(ctx, org.Slug, checks.ListChecksOptions{})
	r.NoError(err)
	r.Len(doc.Checks, 2)

	bySlug := map[string]checks.ExportCheck{}
	for i := range doc.Checks {
		bySlug[doc.Checks[i].Slug] = doc.Checks[i]
	}
	r.True(bySlug["flipped"].QuietIncidents)
	r.False(bySlug["plain"].QuietIncidents)

	// Render as canonical v1: v2 omits quietIncidents-when-false, v1 never omits.
	doc.Version = checks.ExportVersionV1
	rendered, err := checks.MarshalExportDocument(doc)
	r.NoError(err)
	r.Contains(string(rendered), `"quietIncidents": true`)
	r.Contains(string(rendered), `"quietIncidents": false`,
		"canonical v1 must emit quietIncidents on every check, including false")
}

// TestQuietIncidentsExportRoundTripUnchanged is the unchanged-roundtrip guarantee:
// export v2 -> import -> re-export is byte-identical for both a quiet and
// a plain check (v2 uses omitempty, so a check without it's wire entry is
// unchanged from before the field existed).
func TestQuietIncidentsExportRoundTripUnchanged(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, srcOrg := setupApplyService(t, true)
	ctx := t.Context()

	_, err := svc.CreateCheck(ctx, srcOrg.Slug, quietBaseReq("plain"))
	r.NoError(err)

	flipped := quietBaseReq("flipped")
	flipped.QuietIncidents = boolPtr(true)
	_, err = svc.CreateCheck(ctx, srcOrg.Slug, flipped)
	r.NoError(err)

	export1, err := svc.ExportChecks(ctx, srcOrg.Slug, checks.ListChecksOptions{})
	r.NoError(err)
	r.Equal(2, export1.Version)
	normalizeForCompare(export1)
	b1, err := checks.MarshalExportDocument(export1)
	r.NoError(err)
	r.NotContains(string(b1), `"quietIncidents": false`,
		"v2 omits quietIncidents when false, like degradedEnabled")

	cleanOrg := makeCleanOrg(ctx, t, dbSvc, "quiet-clean-org")
	var reimport checks.ExportDocument
	r.NoError(json.Unmarshal(b1, &reimport))
	result, err := svc.ImportChecks(ctx, cleanOrg.Slug, &reimport, false)
	r.NoError(err)
	r.Empty(result.Errors)
	r.Equal(2, result.Created)

	importedFlipped, err := dbSvc.GetCheckByUidOrSlug(ctx, cleanOrg.UID, "flipped")
	r.NoError(err)
	r.True(importedFlipped.QuietIncidents, "the quietIncidents flag must survive import")
	importedPlain, err := dbSvc.GetCheckByUidOrSlug(ctx, cleanOrg.UID, "plain")
	r.NoError(err)
	r.False(importedPlain.QuietIncidents)

	export3, err := svc.ExportChecks(ctx, cleanOrg.Slug, checks.ListChecksOptions{})
	r.NoError(err)
	normalizeForCompare(export3)
	b3, err := checks.MarshalExportDocument(export3)
	r.NoError(err)
	r.Equal(string(b1), string(b3), "round-tripped v2 export must be byte-identical")
}

// TestQuietIncidentsDiffReportsChange pins the plan/diff contract: flipping quietIncidents
// between the stored check and the manifest names the field with both values,
// and an otherwise-identical manifest entry reads as unchanged.
func TestQuietIncidentsDiffReportsChange(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	_, err := svc.CreateCheck(ctx, org.Slug, quietBaseReq("same"))
	r.NoError(err)
	_, err = svc.CreateCheck(ctx, org.Slug, quietBaseReq("moved"))
	r.NoError(err)

	flipped := checks.ExportCheck{
		Name: "moved", Slug: "moved", Type: "http",
		Config:          map[string]any{"url": "https://acme.com/moved"},
		Enabled:         true,
		DegradedEnabled: true,
		SlowAuto:        true,
		QuietIncidents:  true,
	}

	plan, err := svc.ApplyChecks(ctx, org.Slug, doc("apply-org",
		checks.ExportCheck{
			Name: "same", Slug: "same", Type: "http",
			Config:          map[string]any{"url": "https://acme.com/same"},
			Enabled:         true,
			DegradedEnabled: true,
			SlowAuto:        true,
		},
		flipped,
	), checks.ApplyOptions{DryRun: true})
	r.NoError(err)

	changes := map[string][]checks.CheckFieldChange{}
	for _, e := range plan.Plan {
		changes[e.Slug] = e.Changes
	}
	r.Empty(changes["same"], "an unchanged quietIncidents must not read as a change")
	r.Contains(changes["moved"], checks.CheckFieldChange{
		Field: "quietIncidents", From: "false", To: "true",
	})
}
