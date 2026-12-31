package idp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
)

func TestSecretWithoutAMasterKey(t *testing.T) {
	t.Parallel()

	for name, orgUID := range map[string]string{"an organization": "org", "the server": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			sealed, err := Secrets{}.Seal(t.Context(), orgUID, "s3cret")
			r.NoError(err)
			r.True(credentials.IsPlaintextEnvelope(sealed))

			secret, err := Secrets{}.Open(t.Context(), orgUID, sealed)
			r.NoError(err)
			r.Equal("s3cret", secret)

			_, err = Secrets{}.Open(t.Context(), orgUID, `{"v":1,"alg":"AES-256-GCM","nonce":"","ct":""}`)
			r.ErrorIs(err, ErrSecretUnreadable)
		})
	}
}

func TestSecretWithAMasterKey(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	ring, err := credentials.NewKeyRing([]byte("0123456789abcdef0123456789abcdef"))
	r.NoError(err)

	secrets := Secrets{
		Org:    credentials.NewServiceWithRing(ring, credentials.NewParamStore(dbSvc)),
		System: credentials.NewSystemSealerWithRing(ring, dbSvc),
	}

	for _, orgUID := range []string{org.UID, ""} {
		sealed, err := secrets.Seal(ctx, orgUID, "s3cret")
		r.NoError(err)
		r.True(credentials.RequiresKey(sealed))
		r.NotContains(sealed, "s3cret")

		secret, err := secrets.Open(ctx, orgUID, sealed)
		r.NoError(err)
		r.Equal("s3cret", secret)

		other := org.UID
		if orgUID != "" {
			other = ""
		}

		_, err = secrets.Open(ctx, other, sealed)
		r.ErrorIs(err, ErrSecretUnreadable, "the two keys are not interchangeable")
	}
}
