package dbcontract

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// runPublicCheckStatus pins the public view of the status counts (issue
// #1826) to models.Check.PublicStatus: one group and one aggregate per case,
// each with a single member, so the SQL and the Go rule are compared case by
// case on every dialect.
//
//nolint:funlen // linear contract scenario
func runPublicCheckStatus(t *testing.T, fix *fixture) {
	t.Helper()

	ctx := t.Context()
	must := require.New(t)
	svc := fix.svc

	page := models.NewStatusPage(fix.org.UID, "Public status", "public-status")
	must.NoError(svc.CreateStatusPage(ctx, page))

	section := models.NewStatusPageSection(page.UID, "Core", "core", 0)
	must.NoError(svc.CreateStatusPageSection(ctx, section))

	changedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	after := func(d time.Duration) *time.Time {
		at := changedAt.Add(d)

		return &at
	}
	pending := models.SampleStatePending

	cases := []struct {
		slug       string
		status     models.CheckStatus
		changedAt  *time.Time
		lastResult *time.Time
		sample     *string
		want       models.CheckStatus
	}{
		{"pub-blip", models.CheckStatusValidating, &changedAt, after(119 * time.Second), nil, models.CheckStatusValidating},
		{"pub-settled", models.CheckStatusValidating, &changedAt, after(120 * time.Second), nil, models.CheckStatusDegraded},
		{"pub-no-result", models.CheckStatusValidating, &changedAt, nil, nil, models.CheckStatusValidating},
		{"pub-no-change", models.CheckStatusValidating, nil, after(time.Hour), nil, models.CheckStatusValidating},
		{"pub-sample", models.CheckStatusValidating, &changedAt, after(time.Hour), &pending, models.CheckStatusValidating},
		{"pub-down", models.CheckStatusDown, &changedAt, after(time.Hour), nil, models.CheckStatusDown},
		{"pub-up", models.CheckStatusUp, &changedAt, after(time.Hour), nil, models.CheckStatusUp},
	}

	name := "Component"
	groupUIDs := make([]string, len(cases))
	resourceUIDs := make([]string, len(cases))

	for i := range cases {
		tcase := &cases[i]

		group := models.NewCheckGroup(fix.org.UID, tcase.slug, tcase.slug)
		must.NoError(svc.CreateCheckGroup(ctx, group))

		check := models.NewCheck(fix.org.UID, tcase.slug, "http")
		check.CheckGroupUID = &group.UID
		check.Status = tcase.status
		check.StatusChangedAt = tcase.changedAt
		check.LastResultAt = tcase.lastResult
		check.SampleState = tcase.sample
		must.NoError(svc.CreateCheck(ctx, check))

		resource := models.NewStatusPageAggregateResource(section.UID,
			&models.ResourceSelector{CheckUIDs: []string{check.UID}}, i+1)
		resource.PublicName = &name
		must.NoError(svc.CreateStatusPageResource(ctx, resource))
		must.NoError(svc.UpdateStatusPageResourceMembers(ctx, resource.UID, []string{check.UID}, nil))

		stored, err := svc.GetCheck(ctx, fix.org.UID, check.UID)
		must.NoError(err)
		must.Equal(tcase.want, stored.PublicStatus(), tcase.slug)

		groupUIDs[i], resourceUIDs[i] = group.UID, resource.UID
	}

	internal, err := svc.GetCheckGroupStatusCounts(ctx, fix.org.UID, models.CheckStatusViewInternal)
	must.NoError(err)

	public, err := svc.GetCheckGroupStatusCounts(ctx, fix.org.UID, models.CheckStatusViewPublic)
	must.NoError(err)

	members, err := svc.GetStatusPageResourceMemberStatusCounts(ctx, fix.org.UID, resourceUIDs)
	must.NoError(err)

	for i := range cases {
		tcase := &cases[i]
		want := map[models.CheckStatus]int{tcase.want: 1}

		must.Equal(map[models.CheckStatus]int{tcase.status: 1}, internal[groupUIDs[i]], tcase.slug)
		must.Equal(want, public[groupUIDs[i]], tcase.slug)
		must.Equal(want, members[resourceUIDs[i]], tcase.slug)
	}
}
