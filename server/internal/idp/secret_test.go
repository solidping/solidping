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

// TestSealStored: a server that gets a master key seals the secrets it already
// had, and they still open.
func TestSealStored(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	ctx := t.Context()

	store, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(store.Initialize(ctx))
	t.Cleanup(func() { _ = store.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(store.CreateOrganization(ctx, org))

	live, err := Secrets{}.Seal(ctx, org.UID, "live")
	r.NoError(err)
	draft, err := Secrets{}.Seal(ctx, org.UID, "draft")
	r.NoError(err)

	own := models.NewSSOConnection(org.UID, "Acme SSO")
	own.ClientSecret, own.DraftClientSecret = &live, &draft
	r.NoError(store.SaveSSOConnection(ctx, own))

	server := models.NewSSOConnection("", "Server SSO")
	server.ClientSecret = &live
	_, err = store.EnsureServerSSOConnection(ctx, server)
	r.NoError(err)

	counts := func(plaintext, sealed int) {
		gotPlaintext, gotSealed, countErr := CountSecrets(ctx, store)
		r.NoError(countErr)
		r.Equal([]int{plaintext, sealed}, []int{gotPlaintext, gotSealed})
	}
	counts(3, 0)

	count, err := Secrets{}.SealStored(ctx, store, false)
	r.NoError(err)
	r.Zero(count, "nothing to seal with")

	ring, err := credentials.NewKeyRing([]byte("0123456789abcdef0123456789abcdef"))
	r.NoError(err)

	secrets := Secrets{
		Org:    credentials.NewServiceWithRing(ring, credentials.NewParamStore(store)),
		System: credentials.NewSystemSealerWithRing(ring, store),
	}

	count, err = secrets.SealStored(ctx, store, true)
	r.NoError(err)
	r.Equal(3, count)
	counts(3, 0)

	for _, want := range []int{3, 0} {
		count, err = secrets.SealStored(ctx, store, false)
		r.NoError(err)
		r.Equal(want, count)
		counts(0, 3)
	}

	own, err = store.GetSSOConnection(ctx, org.UID)
	r.NoError(err)
	server, err = store.GetSSOConnection(ctx, "")
	r.NoError(err)

	for want, stored := range map[string]*string{"live": own.ClientSecret, "draft": own.DraftClientSecret} {
		secret, openErr := secrets.Open(ctx, org.UID, *stored)
		r.NoError(openErr)
		r.Equal(want, secret)
	}

	secret, err := secrets.Open(ctx, "", *server.ClientSecret)
	r.NoError(err)
	r.Equal("live", secret)
}
