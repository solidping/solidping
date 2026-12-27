package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

// A reputation check created through MCP without a confirmation period gets 0.
func TestCreateReputationCheckConfirmationDefault(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("mcp-reputation", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	creds, err := credentials.NewService(nil, nil)
	r.NoError(err)

	handler := &Handler{checksSvc: checks.NewService(dbSvc, notifier.NewLocalEventNotifier(), creds, nil)}
	result := handler.toolCreateCheck(ctx, org.Slug, map[string]any{
		"type": "reputation", "slug": "rep", "config": map[string]any{"url": "acme.com", "apiKey": "k"},
	})
	r.False(result.IsError, "%+v", result.Content)

	check, err := dbSvc.GetCheckByUidOrSlug(ctx, org.UID, "rep")
	r.NoError(err)
	r.Zero(check.ConfirmationPeriodSeconds)
}
