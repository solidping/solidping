package sqlite_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
)

// TestChangeCheckConnectionsReportsFailures: a failed removal and a failed
// insert are errors, not silent successes.
func TestChangeCheckConnectionsReportsFailures(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		stmt, message string
		add, remove   []string
	}{
		"remove": {"DROP TABLE check_channels", "remove check integrations", nil, []string{uuid.NewString()}},
		"add":    {"DROP TABLE check_channels", "add check integrations", []string{uuid.NewString()}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx := t.Context()

			svc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
			r.NoError(err)
			r.NoError(svc.Initialize(ctx))
			t.Cleanup(func() { _ = svc.Close() })

			_, err = svc.DB().ExecContext(ctx, tc.stmt)
			r.NoError(err)

			check := &models.Check{UID: uuid.NewString(), OrganizationUID: uuid.NewString()}
			err = svc.ChangeCheckConnections(ctx, check, tc.add, tc.remove)
			r.ErrorContains(err, tc.message)
		})
	}
}
