package db_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
)

// TestSCIMReadErrorsRefuse: a membership is refused when the SCIM records or
// their addresses cannot be read, and nothing is half written (spec
// 2026-12-31-04).
func TestSCIMReadErrorsRefuse(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	svc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(svc.Initialize(ctx))
	t.Cleanup(func() { _ = svc.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(svc.CreateOrganization(ctx, org))

	user := models.NewUser("alice@acme.com")
	r.NoError(svc.CreateUser(ctx, user))

	other := models.NewUser("carol@acme.com")
	r.NoError(svc.CreateUser(ctx, other))

	record := models.NewSCIMUser(org.UID, user.UID, "alice@acme.com")
	r.NoError(svc.SaveSCIMUser(ctx, record))

	drop := func(table string) {
		_, dropErr := svc.DB().ExecContext(ctx, "DROP TABLE "+table)
		r.NoError(dropErr)
	}
	refuses := func(user *models.User) {
		checkErr := db.CheckNotDeprovisioned(ctx, svc, org.UID, user)
		r.Error(checkErr)
		r.NotErrorIs(checkErr, db.ErrDeprovisioned)
	}

	drop("scim_user_addresses")
	refuses(other)
	r.NoError(db.BackfillSCIMAddresses(ctx, svc.DB()), "a database that has not reached the migration")
	r.Error(svc.SaveSCIMUser(ctx, record))

	record.Active = false
	r.Error(svc.SaveSCIMUser(ctx, record), "a removal the addresses do not follow is refused")

	saved, err := svc.GetSCIMUser(ctx, org.UID, record.UID)
	r.NoError(err)
	r.True(saved.Active)

	r.Error(svc.AnonymizeUser(ctx, user.UID, time.Now()))

	kept, err := svc.GetUser(ctx, user.UID)
	r.NoError(err)
	r.Equal("alice@acme.com", kept.Email)

	drop("scim_users")
	refuses(user)

	_, err = svc.DB().ExecContext(ctx, "CREATE TABLE scim_user_addresses (scim_user_uid text)")
	r.NoError(err)
	r.Error(db.BackfillSCIMAddresses(ctx, svc.DB()))
	r.Error(svc.SaveSCIMUser(ctx, record))
	r.Error(svc.AnonymizeUser(ctx, user.UID, time.Now()))
}
