package postgres

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// TestComponentSubscriptionsMigrationPostgres pins the PostgreSQL half of the
// component-subscriptions section of 072 (spec 2027-01-01-07): every existing
// subscriber follows the whole page (NULL), and the JSON value null is refused.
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

	run("072_v0_82_0.tx.down.sql")

	_, err := svc.db.ExecContext(ctx, `insert into status_page_subscriber
		(uid, organization_uid, status_page_uid, email, confirm_token, unsubscribe_token, scope)
		values (gen_random_uuid(), ?, ?, 'alice@acme.com', 'c1', 'u1', 'page')`, org.UID, page.UID)
	r.NoError(err)

	pubUID := uuid.NewString()
	_, err = svc.db.ExecContext(ctx, `insert into incident_publications
		(uid, organization_uid, status_page_uid, public_title) values (?, ?, ?, 'Trouble')`, pubUID, org.UID, page.UID)
	r.NoError(err)

	run("072_v0_82_0.tx.up.sql")

	subs, err := svc.ListSubscribers(ctx, page.UID)
	r.NoError(err)
	r.Len(subs, 1)
	r.Nil(subs[0].ComponentUIDs)

	_, err = svc.db.ExecContext(ctx, `update status_page_subscriber set component_uids = 'null'::jsonb`)
	r.Error(err, "the JSON value null would follow nothing")

	pub, err := svc.GetIncidentPublication(ctx, org.UID, pubUID)
	r.NoError(err)
	r.False(pub.AudienceEveryone)
}
