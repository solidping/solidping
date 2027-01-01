package postgres

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestDeleteComponentDuringAnImpactWritePostgres: an incident that is being
// written on a component while it is deleted keeps its audience too. The
// deletion waits for the impact, then marks its publication
// (spec 2027-01-01-07).
func TestDeleteComponentDuringAnImpactWritePostgres(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	svc := newPubPG(t)

	org := models.NewOrganization("acme", "Acme")
	r.NoError(svc.CreateOrganization(ctx, org))

	check := models.NewCheck(org.UID, "api", "http")
	r.NoError(svc.CreateCheck(ctx, check))

	page := models.NewStatusPage(org.UID, "Status", "status")
	section := models.NewStatusPageSection(page.UID, "Core", "core", 0)
	api := models.NewStatusPageResource(section.UID, check.UID, 0)
	r.NoError(svc.CreateStatusPageWithDefaultSection(ctx, page, section, []*models.StatusPageResource{api}))

	now := time.Now()
	pub := models.NewIncidentPublication(org.UID, page.UID, "Trouble", now)
	r.NoError(svc.CreateIncidentPublication(ctx, pub))

	tx, err := svc.db.BeginTx(ctx, nil)
	r.NoError(err)

	defer func() { _ = tx.Rollback() }()

	_, err = tx.NewInsert().
		Model(models.NewIncidentPublicationImpact(org.UID, pub.UID, api.UID, models.ComponentImpactMajor, now)).
		Exec(ctx)
	r.NoError(err)

	deleted := make(chan error, 1)
	go func() { deleted <- svc.DeleteStatusPageResource(ctx, section.UID, api.UID) }()

	r.Eventually(func() bool {
		var waiting int

		scanErr := svc.db.NewRaw(`select count(*) from pg_stat_activity
			where wait_event_type = 'Lock' and datname = current_database()`).Scan(ctx, &waiting)

		return scanErr == nil && waiting > 0
	}, 10*time.Second, 10*time.Millisecond, "the deletion waits for the impact")

	r.NoError(tx.Commit())
	r.NoError(<-deleted)

	stored, err := svc.GetIncidentPublication(ctx, org.UID, pub.UID)
	r.NoError(err)
	r.True(stored.AudienceEveryone)
}
