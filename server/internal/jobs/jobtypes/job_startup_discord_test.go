package jobtypes

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// noIntegrationsStore cannot list integrations across organizations.
type noIntegrationsStore struct{ db.Service }

func (noIntegrationsStore) ListChannels(
	context.Context, *models.ListIntegrationsFilter,
) ([]*models.Integration, error) {
	return nil, errTestBoom
}

// TestStartup_WarnsAboutUntracedDiscordServers: the boot names the Discord
// integrations whose server has no trace of an install, and failing to list
// them does not stop it.
func TestStartup_WarnsAboutUntracedDiscordServers(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	dbSvc, jctx := startupWorld(t)

	var logs bytes.Buffer

	jctx.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	org := models.NewOrganization("acme", "ACME")
	r.NoError(dbSvc.CreateOrganization(t.Context(), org))

	conn := models.NewIntegration(org.UID, models.ConnectionTypeDiscord, "typed in")
	conn.Settings = models.JSONMap{"guild_id": "G-OTHER"}
	r.NoError(dbSvc.CreateChannel(t.Context(), conn))

	r.NoError((&StartupJobRun{}).Run(t.Context(), jctx))
	r.Contains(logs.String(), conn.UID)

	logs.Reset()

	jctx.DBService = noIntegrationsStore{dbSvc}
	r.NoError((&StartupJobRun{}).Run(t.Context(), jctx))
	r.Contains(logs.String(), "Could not check the Discord installs")
}
