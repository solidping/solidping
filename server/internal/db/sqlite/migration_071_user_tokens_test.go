package sqlite

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlitedriver"
)

// TestMigration071KeepsTheTokens pins the SQLite half of migration 071 (spec
// 2026-12-30-03): user_tokens is rebuilt to admit the tokens of an identity
// provider. Losing a row, or the value of a token that was not hashed yet, would
// sign everybody out and break every API token.
func TestMigration071KeepsTheTokens(t *testing.T) {
	t.Parallel()

	for name, hashedBefore := range map[string]bool{
		"from v0.80, tokens hashed long ago":        true,
		"from before v0.33, tokens still plaintext": false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkMigration071(t, hashedBefore)
		})
	}
}

func checkMigration071(t *testing.T, hashedBefore bool) {
	t.Helper()

	r := require.New(t)
	ctx := context.Background()

	conn, err := sql.Open(sqlitedriver.Name, ":memory:")
	r.NoError(err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetMaxOpenConns(1)

	bunDB := bun.NewDB(conn, sqlitedialect.New())

	exec := func(stmt string) {
		_, execErr := conn.ExecContext(ctx, stmt)
		r.NoError(execErr, stmt)
	}
	hash := func() {
		_, hashErr := db.HashPlaintextUserTokens(ctx, bunDB)
		r.NoError(hashErr)
	}
	dump := func(columns string) string {
		var rows string

		r.NoError(conn.QueryRowContext(ctx, `select group_concat(line, char(10)) from (select `+columns+
			` as line from user_tokens where type <> 'scim' order by uid)`).Scan(&rows))

		return rows
	}

	exec("PRAGMA foreign_keys = ON")

	for _, name := range upMigrationsBefore(t, "071") {
		execMigrationFile(ctx, t, conn, name)
	}

	exec(`insert into organizations (uid, slug, name) values ('org-1','acme','Acme')`)
	exec(`insert into users (uid, email) values ('usr-1','alice@acme.com')`)
	exec(`insert into user_tokens (uid, user_uid, organization_uid, type, properties, expires_at, last_active_at,
		created_at, updated_at, deleted_at, token) values
		('t1','usr-1','org-1','pat','{"name":"CI"}','2030-01-01T00:00:00Z','2026-12-01T00:00:00Z',
		 '2026-01-01T00:00:00Z','2026-02-01T00:00:00Z',null,'value-1'),
		('t2','usr-1',null,'refresh',null,null,null,'2026-01-02T00:00:00Z','2026-01-02T00:00:00Z',null,'value-2'),
		('t3','usr-1','org-1','oauth_refresh','{}',null,null,'2026-01-03T00:00:00Z','2026-01-03T00:00:00Z',
		 '2026-03-01T00:00:00Z','value-3')`)

	if hashedBefore {
		hash()
	}

	const rest = `quote(uid) || quote(user_uid) || quote(organization_uid) || quote(type) || quote(properties) ||
		quote(expires_at) || quote(last_active_at) || quote(created_at) || quote(updated_at) || quote(deleted_at)`

	before := dump(rest)

	execMigrationFile(ctx, t, conn, "071_v0_81_0.tx.up.sql")
	hash()

	r.Equal(before, dump(rest))
	r.Equal(strings.Join([]string{
		models.HashUserToken("value-1"), models.HashUserToken("value-2"), models.HashUserToken("value-3"),
	}, "\n"), dump("token_hash"))
	assertForeignKeysOn(ctx, t, conn)

	exec(`insert into users (uid, email, service_account_type, service_account_organization_uid)
		values ('svc-1','scim@service-accounts.solidping.invalid','scim','org-1')`)
	exec(`insert into user_tokens (uid, user_uid, organization_uid, type, token_hash)
		values ('t4','svc-1','org-1','scim','hash-4')`)

	_, err = conn.ExecContext(ctx, `insert into user_tokens (uid, user_uid, type, token_hash)
		values ('t5','usr-1','other','hash-5')`)
	r.Error(err, "an unknown type is still refused")
	_, err = conn.ExecContext(ctx, `insert into user_tokens (uid, user_uid, type, token_hash)
		values ('t6','usr-1','pat',?)`, models.HashUserToken("value-1"))
	r.Error(err, "a live token hash is still unique")

	execMigrationFile(ctx, t, conn, "071_v0_81_0.tx.down.sql")
	r.Equal(before, dump(rest))

	var left int

	r.NoError(conn.QueryRowContext(ctx, `select count(*) from user_tokens where type = 'scim'`).Scan(&left))
	r.Zero(left)
	r.NoError(conn.QueryRowContext(ctx, `select count(*) from users where deleted_at is null`).Scan(&left))
	r.Equal(1, left, "only the person is left")
}
