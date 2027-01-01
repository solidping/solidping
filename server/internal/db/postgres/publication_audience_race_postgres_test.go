package postgres

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestDeleteComponentDuringAnImpactWritePostgres: an incident that is being
// written on a component while it is deleted keeps its audience too. The
// deletion waits for the impact, then marks its publication. When either step
// fails, the component stays and nothing is marked (spec 2027-01-01-07).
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

	// deleteDuringImpact deletes the component while an impact on it is written,
	// calls waiting once the deletion waits for that impact, then commits it.
	deleteDuringImpact := func(waiting func()) (string, error) {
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
			var count int

			scanErr := svc.db.NewRaw(`select count(*) from pg_stat_activity
				where wait_event_type = 'Lock' and datname = current_database()`).Scan(ctx, &count)

			return scanErr == nil && count > 0
		}, 10*time.Second, 10*time.Millisecond, "the deletion waits for the impact")

		waiting()
		r.NoError(tx.Commit())

		return pub.UID, <-deleted
	}

	everyone := func(pubUID string) bool {
		stored, err := svc.GetIncidentPublication(ctx, org.UID, pubUID)
		r.NoError(err)

		return stored.AudienceEveryone
	}

	requireUntouched := func(pubUID string) {
		r.False(everyone(pubUID))

		_, err := svc.GetStatusPageResource(ctx, section.UID, api.UID)
		r.NoError(err)
	}

	// PostgreSQL gives up on the wait, as with a lock or statement timeout.
	canceled, err := deleteDuringImpact(func() {
		_, cancelErr := svc.db.ExecContext(ctx, `select pg_cancel_backend(pid) from pg_stat_activity
			where wait_event_type = 'Lock' and datname = current_database()`)
		r.NoError(cancelErr)
	})
	r.ErrorContains(err, "lock components")
	requireUntouched(canceled)

	// That impact is over: only the next one is left to mark, and only the pass
	// that follows the wait sees it.
	_, err = svc.db.ExecContext(ctx, `delete from incident_publication_impacts`)
	r.NoError(err)
	_, err = svc.db.ExecContext(ctx, `create function refuse() returns trigger language plpgsql
		as $$ begin raise exception 'refused'; end $$`)
	r.NoError(err)
	_, err = svc.db.ExecContext(ctx, `create trigger refuse before update on incident_publications
		for each row execute function refuse()`)
	r.NoError(err)

	refused, err := deleteDuringImpact(func() {})
	r.ErrorContains(err, "widen publication audiences")
	r.ErrorContains(err, "refused")
	requireUntouched(refused)

	_, err = svc.db.ExecContext(ctx, `drop trigger refuse on incident_publications`)
	r.NoError(err)

	marked, err := deleteDuringImpact(func() {})
	r.NoError(err)
	r.True(everyone(marked))
}
