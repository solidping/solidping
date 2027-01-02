package postgres

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestComponentSubscriptionsMigrationPostgres pins the PostgreSQL half of the
// component-subscriptions section of 073 (spec 2027-01-01-07): every existing
// subscriber follows the whole page (NULL), the JSON value null is refused, and
// the down migration drops the columns without losing a row. It starts from the
// schema of v0.81.0, which has the released 072.
func TestComponentSubscriptionsMigrationPostgres(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	svc := newPubPG(t)

	org := models.NewOrganization("acme", "Acme")
	r.NoError(svc.CreateOrganization(ctx, org))

	page := models.NewStatusPage(org.UID, "Status", "status")
	r.NoError(svc.CreateStatusPage(ctx, page))

	run := func(name string) {
		content, err := os.ReadFile(filepath.Join("migrations", name))
		r.NoError(err)
		_, err = svc.db.ExecContext(ctx, string(content))
		r.NoError(err)
	}

	columns := func() int {
		var count int

		r.NoError(svc.db.NewRaw(`select count(*) from information_schema.columns
			where (table_name, column_name) in
				(('status_page_subscriber', 'component_uids'), ('incident_publications', 'audience_everyone'),
				('incidents', 'integration_uid'), ('incidents', 'alert_key'))`).
			Scan(ctx, &count))

		return count
	}

	run("073_v0_82_0.tx.down.sql")
	r.Zero(columns(), "072 does not have the columns")

	_, err := svc.db.ExecContext(ctx, `select count(*) from sso_connections`)
	r.NoError(err, "072 is applied")

	_, err = svc.db.ExecContext(ctx, `insert into status_page_subscriber
		(uid, organization_uid, status_page_uid, email, confirm_token, unsubscribe_token, scope)
		values (gen_random_uuid(), ?, ?, 'alice@acme.com', 'c1', 'u1', 'page')`, org.UID, page.UID)
	r.NoError(err)

	pubUID := uuid.NewString()
	_, err = svc.db.ExecContext(ctx, `insert into incident_publications
		(uid, organization_uid, status_page_uid, public_title) values (?, ?, ?, 'Trouble')`, pubUID, org.UID, page.UID)
	r.NoError(err)

	existing := models.NewIncident(org.UID, "", time.Now(), "Trouble")
	_, err = svc.db.ExecContext(ctx, `insert into incidents (uid, organization_uid, state, started_at, title)
		values (?, ?, 1, now(), 'Trouble')`, existing.UID, org.UID)
	r.NoError(err)

	run("073_v0_82_0.tx.up.sql")
	r.Equal(4, columns())

	kept, err := svc.GetIncident(ctx, org.UID, existing.UID)
	r.NoError(err)
	r.Nil(kept.IntegrationUID, "no existing incident has an alert source")
	r.Nil(kept.AlertKey)

	subs, err := svc.ListSubscribers(ctx, page.UID)
	r.NoError(err)
	r.Len(subs, 1)
	r.Nil(subs[0].ComponentUIDs)

	_, err = svc.db.ExecContext(ctx, `update status_page_subscriber set component_uids = 'null'::jsonb`)
	r.Error(err, "the JSON value null would follow nothing")

	pub, err := svc.GetIncidentPublication(ctx, org.UID, pubUID)
	r.NoError(err)
	r.False(pub.AudienceEveryone)

	run("073_v0_82_0.tx.down.sql")
	r.Zero(columns())

	for _, table := range []string{"status_page_subscriber", "incident_publications", "incidents"} {
		var rows int

		r.NoError(svc.db.NewRaw("select count(*) from ?", bun.Ident(table)).Scan(ctx, &rows))
		r.Equal(1, rows, table)
	}
}
