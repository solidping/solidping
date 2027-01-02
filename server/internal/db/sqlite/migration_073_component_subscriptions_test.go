package sqlite

import (
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/sqlitedriver"
)

// TestMigration073KeepsWholePageSubscribers pins the SQLite half of the
// component-subscriptions section (spec 2027-01-01-07): every existing
// subscriber follows the whole page (NULL), the JSON value null is refused, and
// the down migration drops the column without losing a row. It starts from the
// schema of v0.81.0, which has the released 072.
func TestMigration073KeepsWholePageSubscribers(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	conn, err := sql.Open(sqlitedriver.Name, ":memory:")
	r.NoError(err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetMaxOpenConns(1)

	for _, name := range upMigrationsBefore(t, "073") {
		execMigrationFile(ctx, t, conn, name)
	}

	_, err = conn.ExecContext(ctx, `select component_uids from status_page_subscriber`)
	r.ErrorContains(err, "no such column", "072 does not have the column")
	_, err = conn.ExecContext(ctx, `select audience_everyone from incident_publications`)
	r.ErrorContains(err, "no such column", "072 does not have the column")

	for _, stmt := range []string{
		`insert into organizations (uid, slug, name) values ('org-1','acme','Acme')`,
		`insert into status_pages (uid, organization_uid, name, slug) values ('page-1','org-1','Status','status')`,
		`insert into status_page_subscriber
			(uid, organization_uid, status_page_uid, email, confirm_token, unsubscribe_token, scope)
			values ('sub-1','org-1','page-1','alice@acme.com','c1','u1','page')`,
		`insert into incident_publications (uid, organization_uid, status_page_uid, public_title)
			values ('pub-1','org-1','page-1','Trouble')`,
		`insert into incidents (uid, organization_uid, state, started_at)
			values ('inc-1','org-1',1,'2027-01-01 00:00:00')`,
	} {
		_, err = conn.ExecContext(ctx, stmt)
		r.NoError(err, stmt)
	}

	execMigrationFile(ctx, t, conn, "073_v0_82_0.tx.up.sql")

	var following int

	r.NoError(conn.QueryRowContext(ctx,
		`select count(*) from status_page_subscriber where component_uids is null`).Scan(&following))
	r.Equal(1, following)

	r.NoError(conn.QueryRowContext(ctx,
		`select count(*) from incident_publications where audience_everyone = 0`).Scan(&following))
	r.Equal(1, following)

	_, err = conn.ExecContext(ctx, `update status_page_subscriber set component_uids = 'null'`)
	r.Error(err, "the JSON value null would follow nothing")
	_, err = conn.ExecContext(ctx, `update status_page_subscriber set component_uids = '["a"]'`)
	r.NoError(err)

	// Alert sources (spec 2027-01-02-02): no existing incident has one, and one
	// alert has one open incident.
	r.NoError(conn.QueryRowContext(ctx,
		`select count(*) from incidents where integration_uid is null and alert_key is null`).Scan(&following))
	r.Equal(1, following)

	_, err = conn.ExecContext(ctx, `insert into integrations (uid, organization_uid, type, name)
		values ('src-1','org-1','alerts','Prometheus')`)
	r.NoError(err)

	const open = `insert into incidents (uid, organization_uid, number, state, started_at, integration_uid, alert_key)
		values (?,'org-1',?,?,'2027-01-01 00:00:00','src-1','disk')`
	for i, state := range []int{1, 2, 2} {
		_, err = conn.ExecContext(ctx, open, uuid.NewString(), 10+i, state)
		r.NoError(err)
	}

	_, err = conn.ExecContext(ctx, open, uuid.NewString(), 20, 1)
	r.ErrorContains(err, "integration_uid")

	execMigrationFile(ctx, t, conn, "073_v0_82_0.tx.down.sql")
	r.NoError(conn.QueryRowContext(ctx, `select count(*) from incidents`).Scan(&following))
	r.Equal(4, following)
	r.NoError(conn.QueryRowContext(ctx, `select count(*) from status_page_subscriber`).Scan(&following))
	r.Equal(1, following)
	r.NoError(conn.QueryRowContext(ctx, `select count(*) from incident_publications`).Scan(&following))
	r.Equal(1, following)
}
