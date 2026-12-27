package checks_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

// The two fields that pick the form of the slow rule, slowAuto and
// slowThresholdMs, over every write path (spec 2026-12-26-04).

func slowCreate(slug string, auto *bool, threshold *int) checks.CreateCheckRequest {
	return checks.CreateCheckRequest{
		Name: slug, Slug: slug, Type: "http", Config: map[string]any{"url": "https://acme.com/" + slug},
		SlowAuto: auto, SlowThresholdMs: threshold,
	}
}

func TestCreateCheckSlowMode(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		auto      *bool
		threshold *int
		wantAuto  bool
		wantMs    int
		wantErr   bool
	}{
		"nothing sent":                   {nil, nil, true, 0, false},
		"automatic":                      {boolPtr(true), nil, true, 0, false},
		"automatic with 0":               {boolPtr(true), intPtr(0), true, 0, false},
		"fixed":                          {boolPtr(false), intPtr(900), false, 900, false},
		"off":                            {boolPtr(false), intPtr(0), false, 0, false},
		"both":                           {boolPtr(true), intPtr(900), false, 0, true},
		"an old client with a threshold": {nil, intPtr(900), false, 900, false},
		"an old client with 0":           {nil, intPtr(0), false, 0, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			rig := newRoundTripRig(t)

			created, err := rig.svc.CreateCheck(t.Context(), rig.org.Slug, slowCreate("acme", tc.auto, tc.threshold))
			if tc.wantErr {
				r.ErrorContains(err, "slowAuto: cannot be true together with slowThresholdMs > 0")

				return
			}

			r.NoError(err)
			r.Equal(tc.wantAuto, created.SlowAuto)
			r.Equal(tc.wantMs, created.SlowThresholdMs)

			stored, err := rig.dbSvc.GetCheckByUidOrSlug(t.Context(), rig.org.UID, "acme")
			r.NoError(err)
			r.Equal(tc.wantAuto, stored.SlowAuto)
		})
	}
}

func TestUpdateCheckSlowMode(t *testing.T) {
	t.Parallel()

	auto := slowCreate("acme", boolPtr(true), nil)
	fixed := slowCreate("acme", nil, intPtr(900))

	cases := map[string]struct {
		from      checks.CreateCheckRequest
		auto      *bool
		threshold *int
		wantAuto  bool
		wantMs    int
		wantErr   bool
	}{
		"an old client sets a threshold":     {auto, nil, intPtr(900), false, 900, false},
		"an old client re-sends 0":           {auto, nil, intPtr(0), true, 0, false},
		"an old client clears the threshold": {fixed, nil, intPtr(0), false, 0, false},
		"automatic resets the threshold":     {fixed, boolPtr(true), nil, true, 0, false},
		"automatic with 0":                   {fixed, boolPtr(true), intPtr(0), true, 0, false},
		"both":                               {fixed, boolPtr(true), intPtr(900), false, 900, true},
		"fixed":                              {auto, boolPtr(false), intPtr(900), false, 900, false},
		"off":                                {auto, boolPtr(false), intPtr(0), false, 0, false},
		"slowAuto false alone keeps the threshold": {fixed, boolPtr(false), nil, false, 900, false},
		"a request about something else":           {auto, nil, nil, true, 0, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)
			ctx := t.Context()
			rig := newRoundTripRig(t)
			r.True(rig.create(t, tc.from))

			description := "edited"
			_, err := rig.svc.UpdateCheck(ctx, rig.org.Slug, "acme", &checks.UpdateCheckRequest{
				Description: &description, SlowAuto: tc.auto, SlowThresholdMs: tc.threshold,
			})
			if tc.wantErr {
				r.ErrorContains(err, "slowAuto")
			} else {
				r.NoError(err)
			}

			got, err := rig.svc.GetCheck(ctx, rig.org.Slug, "acme", checks.GetCheckOptions{})
			r.NoError(err)
			r.Equal(tc.wantAuto, got.SlowAuto)
			r.Equal(tc.wantMs, got.SlowThresholdMs)
		})
	}
}

// TestUpsertAndCloneCarrySlowAuto: the other two write paths, and the state
// that must not follow.
func TestUpsertAndCloneCarrySlowAuto(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	rig := newRoundTripRig(t)

	request := func(auto bool) *checks.UpsertCheckRequest {
		return &checks.UpsertCheckRequest{
			Name: "Acme", Type: "http", Config: map[string]any{"url": "https://acme.com"}, SlowAuto: &auto,
		}
	}

	upserted, created, err := rig.svc.UpsertCheck(ctx, rig.org.Slug, "acme", request(false))
	r.NoError(err)
	r.True(created)
	r.False(upserted.SlowAuto)

	upserted, created, err = rig.svc.UpsertCheck(ctx, rig.org.Slug, "acme", request(true))
	r.NoError(err)
	r.False(created)
	r.True(upserted.SlowAuto)

	now := time.Now()
	r.NoError(rig.dbSvc.UpdateCheck(ctx, upserted.UID, &models.CheckUpdate{
		SlowBaseline: models.SlowBaseline{"eu": {UsualMs: 320, Samples: 60}}, SlowBaselineAt: &now,
	}))

	clone, err := rig.svc.CloneCheck(ctx, rig.org.Slug, "acme", &checks.CloneCheckRequest{})
	r.NoError(err)
	r.True(clone.SlowAuto)
	r.Empty(clone.SlowBaseline, "a clone learns its own usual response time")

	storedClone, err := rig.dbSvc.GetCheckByUidOrSlug(ctx, rig.org.UID, clone.UID)
	r.NoError(err)
	r.Nil(storedClone.SlowBaselineAt)

	r.NoError(rig.dbSvc.UpdateCheck(ctx, upserted.UID, &models.CheckUpdate{SlowAuto: boolPtr(false)}))

	clone, err = rig.svc.CloneCheck(ctx, rig.org.Slug, "acme", &checks.CloneCheckRequest{})
	r.NoError(err)
	r.False(clone.SlowAuto, "a clone of a check that is off stays off")
}

func TestCheckResponseSlowBaseline(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	rig := newRoundTripRig(t)

	created, err := rig.svc.CreateCheck(ctx, rig.org.Slug, slowCreate("acme", nil, nil))
	r.NoError(err)

	wire, err := json.Marshal(created)
	r.NoError(err)
	r.Contains(string(wire), `"slowBaseline":[]`, "learning is an empty list, not null")

	now := time.Now()
	r.NoError(rig.dbSvc.UpdateCheck(ctx, created.UID, &models.CheckUpdate{
		SlowBaseline:   models.SlowBaseline{"us": {UsualMs: 900, Samples: 30}, "eu": {UsualMs: 320, Samples: 60}},
		SlowBaselineAt: &now,
	}))

	got, err := rig.svc.GetCheck(ctx, rig.org.Slug, "acme", checks.GetCheckOptions{})
	r.NoError(err)
	r.Equal([]checks.SlowBaselineResponse{
		{Region: "eu", UsualMs: 320, LimitMs: 1320, Samples: 60},
		{Region: "us", UsualMs: 900, LimitMs: 3600, Samples: 30},
	}, got.SlowBaseline)

	// Nothing refreshes it once the rule is off, so it is not shown.
	off, err := rig.svc.UpdateCheck(ctx, rig.org.Slug, "acme", &checks.UpdateCheckRequest{SlowAuto: boolPtr(false)})
	r.NoError(err)
	r.Empty(off.SlowBaseline)
}

// TestSlowModeRoundTripsThroughExportImport: every valid combination comes back
// as it left, in another organization, and the baseline never travels.
func TestSlowModeRoundTripsThroughExportImport(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()
	source, target := newRoundTripRig(t), newRoundTripRig(t)

	r.True(source.create(t, slowCreate("auto", nil, nil)))
	r.True(source.create(t, slowCreate("fixed", nil, intPtr(900))))
	r.True(source.create(t, slowCreate("off", boolPtr(false), intPtr(0))))

	autoCheck, err := source.dbSvc.GetCheckByUidOrSlug(ctx, source.org.UID, "auto")
	r.NoError(err)

	now := time.Now()
	r.NoError(source.dbSvc.UpdateCheck(ctx, autoCheck.UID, &models.CheckUpdate{
		SlowBaseline: models.SlowBaseline{"eu": {UsualMs: 320, Samples: 60}}, SlowBaselineAt: &now,
	}))

	doc, err := source.svc.ExportChecks(ctx, source.org.Slug, checks.ListChecksOptions{})
	r.NoError(err)

	rendered, err := checks.MarshalExportDocument(doc)
	r.NoError(err)
	r.Contains(string(rendered), `"slowAuto": true`)
	r.NotContains(string(rendered), "aseline", "state is never exported")

	var parsed checks.ExportDocument
	r.NoError(json.Unmarshal(rendered, &parsed))

	result, err := target.svc.ImportChecks(ctx, target.org.Slug, &parsed, false)
	r.NoError(err)
	r.Empty(result.Errors)

	for slug, want := range map[string]struct {
		auto bool
		ms   int
	}{"auto": {true, 0}, "fixed": {false, 900}, "off": {false, 0}} {
		stored, getErr := target.dbSvc.GetCheckByUidOrSlug(ctx, target.org.UID, slug)
		r.NoError(getErr)
		r.Equal(want.auto, stored.SlowAuto, slug)
		r.Equal(want.ms, stored.EffectiveSlowThresholdMs(), slug)
		r.Nil(stored.SlowBaselineAt, slug)
	}

	// Applying the same document again is not a change; flipping slowAuto is.
	plan, err := target.svc.ApplyChecks(ctx, target.org.Slug, &parsed, checks.ApplyOptions{DryRun: true})
	r.NoError(err)

	planned, err := json.Marshal(plan)
	r.NoError(err)
	r.NotContains(string(planned), "slowAuto")

	for i := range parsed.Checks {
		parsed.Checks[i].SlowAuto = false
	}

	plan, err = target.svc.ApplyChecks(ctx, target.org.Slug, &parsed, checks.ApplyOptions{DryRun: true})
	r.NoError(err)

	planned, err = json.Marshal(plan)
	r.NoError(err)
	r.Contains(string(planned), "slowAuto")

	// A document asking for both forms is refused.
	both := checks.ExportDocument{Version: parsed.Version, Checks: parsed.Checks[:1]}
	both.Checks[0].SlowAuto = true
	both.Checks[0].SlowThresholdMs = intPtr(900)

	result, err = target.svc.ImportChecks(ctx, target.org.Slug, &both, false)
	r.NoError(err)
	r.NotEmpty(result.Errors)
}
