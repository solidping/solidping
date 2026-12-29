package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errStoreDown = errors.New("store down")

// brokenStore is a store where the state entries whose key contains failGet or
// failSet, the member list or the guild mapping cannot be reached.
type brokenStore struct {
	db.Service
	failGet, failSet                       string
	failMembers, failProvider, failListing bool
	// failList is for the state entries.
	failList bool
}

func (b *brokenStore) GetStateEntry(ctx context.Context, org *string, key string) (*models.StateEntry, error) {
	if b.failGet != "" && strings.Contains(key, b.failGet) {
		return nil, errStoreDown
	}

	return b.Service.GetStateEntry(ctx, org, key)
}

func (b *brokenStore) ListStateEntries(
	ctx context.Context, org *string, prefix string,
) ([]*models.StateEntry, error) {
	if b.failList {
		return nil, errStoreDown
	}

	return b.Service.ListStateEntries(ctx, org, prefix)
}

func (b *brokenStore) SetStateEntry(
	ctx context.Context, org *string, key string, value *models.JSONMap, ttl *time.Duration,
) error {
	if b.failSet != "" && strings.Contains(key, b.failSet) {
		return errStoreDown
	}

	return b.Service.SetStateEntry(ctx, org, key, value, ttl)
}

func (b *brokenStore) ListMembersByOrg(ctx context.Context, org string) ([]*models.OrganizationMember, error) {
	if b.failMembers {
		return nil, errStoreDown
	}

	return b.Service.ListMembersByOrg(ctx, org)
}

func (b *brokenStore) GetOrganizationProviderByProviderID(
	ctx context.Context, provider models.ProviderType, id string,
) (*models.OrganizationProvider, error) {
	if b.failProvider {
		return nil, errStoreDown
	}

	return b.Service.GetOrganizationProviderByProviderID(ctx, provider, id)
}

func (b *brokenStore) ListChannels(
	ctx context.Context, filter *models.ListIntegrationsFilter,
) ([]*models.Integration, error) {
	if b.failListing {
		return nil, errStoreDown
	}

	return b.Service.ListChannels(ctx, filter)
}

// answerChannel makes the fake answer every lookup with info.
func (f *fakeDiscord) answerChannel(t *testing.T, status int, info *ChannelInfo) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	f.lookup = func(w http.ResponseWriter, _ string) {
		w.WriteHeader(status)
		assert.NoError(t, json.NewEncoder(w).Encode(info))
	}
}

func (f *fakeDiscord) lookupCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.lookups
}

func (e *dmDestEnv) guard(store db.Service) *DestinationGuard {
	return NewDestinationGuard(store, func() *BotClient { return e.svc.newBotClient("test-bot-token") })
}

func (e *dmDestEnv) linkAlice(ctx context.Context, t *testing.T) {
	t.Helper()

	require.NoError(t, e.svc.db.UpsertUserIntegrationIdentity(ctx, models.NewUserIntegrationIdentity(
		e.org.UID, e.conn.UID, e.linked.UID, "SNOW-ALICE", "Alice", models.IdentitySourceManual)))
}

// TestDestinationGuardChannels covers what Discord can answer about a channel
// that was never seen.
func TestDestinationGuardChannels(t *testing.T) {
	t.Parallel()

	alice := []User{{ID: "SNOW-ALICE"}}
	cases := map[string]struct {
		status int
		info   ChannelInfo
		want   error
	}{
		"own guild":     {http.StatusOK, ChannelInfo{ID: "C-1", GuildID: "G-ACME"}, nil},
		"other guild":   {http.StatusOK, ChannelInfo{ID: "C-1", GuildID: "G-OTHER"}, ErrDestinationNotAllowed},
		"other channel": {http.StatusOK, ChannelInfo{ID: "C-2", GuildID: "G-ACME"}, ErrDestinationNotAllowed},
		"member DM":     {http.StatusOK, ChannelInfo{ID: "C-1", Type: ChannelTypeDM, Recipients: alice}, nil},
		"stranger DM": {
			http.StatusOK,
			ChannelInfo{ID: "C-1", Type: ChannelTypeDM, Recipients: []User{{ID: "SNOW-EVE"}}},
			ErrDestinationNotAllowed,
		},
		"neither guild nor DM": {http.StatusOK, ChannelInfo{ID: "C-1"}, ErrDestinationNotAllowed},
		"unknown":              {http.StatusNotFound, ChannelInfo{}, ErrDestinationNotAllowed},
		"not visible":          {http.StatusForbidden, ChannelInfo{}, ErrDestinationNotAllowed},
		"outage":               {http.StatusBadGateway, ChannelInfo{}, ErrDestinationUnconfirmed},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			ctx, env := setupDMDestEnv(t)
			env.linkAlice(ctx, t)
			env.fake.answerChannel(t, tc.status, &tc.info)

			err := env.guard(env.svc.db).Authorize(ctx, env.conn, "C-1")
			if tc.want == nil {
				r.NoError(err)
			} else {
				r.ErrorIs(err, tc.want)
			}
		})
	}
}

// TestDestinationGuardRemembersTheAnswer: Discord is asked once per channel,
// and an outage afterwards changes neither a yes nor a no.
func TestDestinationGuardRemembersTheAnswer(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, env := setupDMDestEnv(t)
	guard := env.guard(env.svc.db)

	r.NoError(guard.Authorize(ctx, env.conn, "C-ALERTS"))
	env.fake.answerChannel(t, http.StatusOK, &ChannelInfo{ID: "C-FOREIGN", GuildID: "G-OTHER"})
	r.ErrorIs(guard.Authorize(ctx, env.conn, "C-FOREIGN"), ErrDestinationNotAllowed)

	env.fake.answerChannel(t, http.StatusBadGateway, &ChannelInfo{})
	r.NoError(guard.Authorize(ctx, env.conn, "C-ALERTS"))
	r.ErrorIs(guard.Authorize(ctx, env.conn, "C-FOREIGN"), ErrDestinationNotAllowed)
	r.Equal(2, env.fake.lookupCount())
}

// TestDestinationGuardAcceptsAnOpenedDM: the DM OpenDMDestination returned is
// accepted without asking Discord, for that integration only.
func TestDestinationGuardAcceptsAnOpenedDM(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, env := setupDMDestEnv(t)
	env.linkAlice(ctx, t)
	env.fake.answerChannel(t, http.StatusBadGateway, &ChannelInfo{})

	resp, err := env.svc.OpenDMDestination(ctx, env.org.Slug, env.conn.UID, "SNOW-ALICE")
	r.NoError(err)
	r.NoError(env.guard(env.svc.db).Authorize(ctx, env.conn, resp.ChannelID))
	r.Zero(env.fake.lookupCount())

	other := *env.conn
	other.UID = "another-integration"
	r.ErrorIs(env.guard(env.svc.db).Authorize(ctx, &other, resp.ChannelID), ErrDestinationUnconfirmed)
}

// TestDestinationGuardStoreFailures: a store failure never reads as a yes,
// except the one that only loses the cached answer.
func TestDestinationGuardStoreFailures(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, env := setupDMDestEnv(t)
	env.linkAlice(ctx, t)

	for _, store := range []*brokenStore{{failGet: "discord/dm/"}, {failGet: "discord/channel/"}} {
		store.Service = env.svc.db
		r.ErrorIs(env.guard(store).Authorize(ctx, env.conn, "C-1"), errStoreDown)
	}

	r.NoError(env.guard(&brokenStore{Service: env.svc.db, failSet: "discord/channel/"}).
		Authorize(ctx, env.conn, "C-1"))

	env.fake.answerChannel(t, http.StatusOK,
		&ChannelInfo{ID: "DM-1", Type: ChannelTypeDM, Recipients: []User{{ID: "SNOW-ALICE"}}})

	for _, store := range []*brokenStore{{failMembers: true}, {failSet: "discord/dm/"}} {
		store.Service = env.svc.db
		r.ErrorIs(env.guard(store).Authorize(ctx, env.conn, "DM-1"), errStoreDown)
	}

	store := env.svc.db
	env.svc.db = &brokenStore{Service: store, failSet: "discord/dm/"}
	_, err := env.svc.OpenDMDestination(ctx, env.org.Slug, env.conn.UID, "SNOW-ALICE")
	r.ErrorIs(err, errStoreDown)

	env.svc.db = &brokenStore{Service: store, failMembers: true}
	_, err = env.svc.OpenDMDestination(ctx, env.org.Slug, env.conn.UID, "SNOW-ALICE")
	r.ErrorIs(err, ErrDiscordUserNotResolved)
}

// TestConfigDestinationGuardWithoutToken: an instance without a bot confirms
// nothing.
func TestConfigDestinationGuardWithoutToken(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, env := setupDMDestEnv(t)

	for _, cfg := range []*config.Config{nil, {}} {
		r.ErrorIs(NewConfigDestinationGuard(env.svc.db, cfg).Authorize(ctx, env.conn, "C-1"),
			ErrDestinationUnconfirmed)
	}
}

// TestWarnUntracedInstalls: only an integration whose guild its organization
// never installed the bot in is reported, and reconnecting it clears it.
func TestWarnUntracedInstalls(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, fake := setupDiscordService(t)

	var logs bytes.Buffer

	log := slog.New(slog.NewTextHandler(&logs, nil))

	home := models.NewOrganization("acme", "ACME")
	r.NoError(svc.db.CreateOrganization(ctx, home))
	second := models.NewOrganization("acme-second", "ACME second")
	r.NoError(svc.db.CreateOrganization(ctx, second))

	_, err := completeInstall(ctx, t, svc, home.Slug)
	r.NoError(err)

	// The home organization of a guild installed before traces existed.
	mapped := models.NewIntegration(home.UID, models.ConnectionTypeDiscord, "mapped")
	mapped.Settings = models.JSONMap{"guild_id": "G-MAPPED"}
	r.NoError(svc.db.CreateChannel(ctx, mapped))
	r.NoError(svc.db.CreateOrganizationProvider(ctx,
		models.NewOrganizationProvider(home.UID, models.ProviderTypeDiscord, "G-MAPPED")))

	webhook := models.NewIntegration(second.UID, models.ConnectionTypeDiscord, "webhook")
	webhook.Settings = models.JSONMap{"webhook_url": "https://discord.com/api/webhooks/1/acme"}
	r.NoError(svc.db.CreateChannel(ctx, webhook))

	typed := models.NewIntegration(second.UID, models.ConnectionTypeDiscord, "typed")
	typed.Settings = models.JSONMap{"guild_id": fake.guild.ID}
	r.NoError(svc.db.CreateChannel(ctx, typed))

	count, err := WarnUntracedInstalls(ctx, svc.db, log)
	r.NoError(err)
	r.Equal(1, count)
	r.Contains(logs.String(), typed.UID)
	r.NotContains(logs.String(), mapped.UID)

	_, err = completeInstall(ctx, t, svc, second.Slug)
	r.NoError(err)

	count, err = WarnUntracedInstalls(ctx, svc.db, log)
	r.NoError(err)
	r.Zero(count)

	for _, store := range []*brokenStore{
		{failListing: true}, {failGet: "discord/install/"},
	} {
		store.Service = svc.db
		_, err = WarnUntracedInstalls(ctx, store, log)
		r.ErrorIs(err, errStoreDown)
	}

	unmapped := &brokenStore{Service: svc.db, failProvider: true}
	_, err = hasInstallTrace(ctx, unmapped, home.UID, "G-MAPPED")
	r.ErrorIs(err, errStoreDown)

	// An install whose trace cannot be written fails, so it is run again.
	store := svc.db
	svc.db = &brokenStore{Service: store, failSet: "discord/install/"}
	_, err = completeInstall(ctx, t, svc, home.Slug)
	r.ErrorIs(err, errStoreDown)
}

// TestInstalledIntegrationCanUseItsChannels: the integration the bot install
// creates may post in the channels of the server it was installed in.
func TestInstalledIntegrationCanUseItsChannels(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx, svc, _ := setupDiscordService(t)

	org := models.NewOrganization("acme", "ACME")
	r.NoError(svc.db.CreateOrganization(ctx, org))

	result, err := completeInstall(ctx, t, svc, org.Slug)
	r.NoError(err)

	conn, err := svc.db.GetChannel(ctx, result.ConnectionUID)
	r.NoError(err)

	guard := NewDestinationGuard(svc.db, func() *BotClient { return svc.newBotClient("test-bot-token") })
	r.NoError(guard.Authorize(ctx, conn, "C-ALERTS"))
}
