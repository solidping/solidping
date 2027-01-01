package jobtypes

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// Two servers of one process each ask their own resolver, and a server without
// one never borrows another's: its database may be closed already.
func TestResolveOnCallUser_BelongsToTheServer(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	serverOf := func(user *models.User) *jobdef.JobContext {
		return &jobdef.JobContext{Services: &services.Registry{
			OnCall: func(context.Context, string, time.Time) (*models.User, error) { return user, nil },
		}}
	}

	ana, bob := models.NewUser("ana@acme.test"), models.NewUser("bob@acme.test")
	first, second := serverOf(ana), serverOf(bob)

	got, err := resolveOnCallUser(t.Context(), first, "rota", time.Now())
	r.NoError(err)
	r.Equal(ana.UID, got.UID)

	got, err = resolveOnCallUser(t.Context(), second, "rota", time.Now())
	r.NoError(err)
	r.Equal(bob.UID, got.UID)

	for _, bare := range []*jobdef.JobContext{{}, {Services: &services.Registry{}}} {
		_, err = resolveOnCallUser(t.Context(), bare, "rota", time.Now())
		r.ErrorIs(err, ErrOnCallResolverNotWired)
	}
}
