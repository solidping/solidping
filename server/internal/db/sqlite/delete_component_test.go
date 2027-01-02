package sqlite

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestDeleteComponentIsAllOrNothing: a component is only deleted together with
// the mark that keeps its followers in the open incident, and the mark is only
// kept together with the deletion (spec 2027-01-01-07).
func TestDeleteComponentIsAllOrNothing(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	svc, err := New(ctx, Config{InMemory: true})
	r.NoError(err)
	t.Cleanup(func() { _ = svc.Close() })
	r.NoError(svc.Initialize(ctx))

	org := models.NewOrganization("acme", "Acme")
	r.NoError(svc.CreateOrganization(ctx, org))

	check := models.NewCheck(org.UID, "api", "http")
	r.NoError(svc.CreateCheck(ctx, check))

	page := models.NewStatusPage(org.UID, "Status", "status")
	section := models.NewStatusPageSection(page.UID, "Core", "core", 0)
	api := models.NewStatusPageResource(section.UID, check.UID, 0)
	r.NoError(svc.CreateStatusPageWithDefaultSection(ctx, page, section, []*models.StatusPageResource{api}))

	pub := models.NewIncidentPublication(org.UID, page.UID, "Trouble", time.Now())
	r.NoError(svc.CreateIncidentPublication(ctx, pub))
	_, err = svc.db.NewInsert().
		Model(models.NewIncidentPublicationImpact(org.UID, pub.UID, api.UID, models.ComponentImpactMajor, time.Now())).
		Exec(ctx)
	r.NoError(err)

	requireUntouched := func() {
		stored, getErr := svc.GetIncidentPublication(ctx, org.UID, pub.UID)
		r.NoError(getErr)
		r.False(stored.AudienceEveryone)

		_, getErr = svc.GetStatusPageResource(ctx, section.UID, api.UID)
		r.NoError(getErr)
	}

	for _, failing := range []string{"update on incident_publications", "delete on status_page_resources"} {
		_, err = svc.db.ExecContext(ctx,
			"create trigger refuse before "+failing+" begin select raise(abort, 'refused'); end")
		r.NoError(err)

		r.ErrorContains(svc.DeleteStatusPageResource(ctx, section.UID, api.UID), "refused", failing)
		r.ErrorContains(svc.CreateStatusPageResources(ctx, section.UID, []string{api.UID}, nil), "refused", failing)
		requireUntouched()

		_, err = svc.db.ExecContext(ctx, "drop trigger refuse")
		r.NoError(err)
	}

	r.NoError(svc.DeleteStatusPageResource(ctx, section.UID, api.UID))
}
