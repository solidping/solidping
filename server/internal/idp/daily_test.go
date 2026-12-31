package idp

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

type upkeepEnv struct {
	*require.Assertions
	t      *testing.T
	db     *sqlite.Service
	org    *models.Organization
	upkeep *Upkeep
	now    time.Time
	values []string
	err    error
}

func newUpkeepEnv(t *testing.T) *upkeepEnv {
	t.Helper()

	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	for address, role := range map[string]models.MemberRole{
		"alice@acme.com": models.MemberRoleOwner, "bob@acme.com": models.MemberRoleAdmin,
	} {
		user := models.NewUser(address)
		r.NoError(dbSvc.CreateUser(ctx, user))
		r.NoError(dbSvc.CreateOrganizationMember(ctx, models.NewOrganizationMember(org.UID, user.UID, role)))
	}

	env := &upkeepEnv{Assertions: r, t: t, db: dbSvc, org: org, now: time.Date(2027, 1, 10, 6, 0, 0, 0, time.UTC)}
	env.upkeep = &Upkeep{
		DB: dbSvc, Jobs: jobsvc.NewService(dbSvc.DB(), dbSvc, notifier.NewLocalEventNotifier(), nil),
		BaseURL: "https://solidping.acme.com",
		Logger:  slog.New(slog.DiscardHandler), Now: func() time.Time { return env.now },
		Resolver: fakeResolver(nil, nil, nil, nil),
	}
	env.upkeep.Resolver.LookupTXT = func(context.Context, string) ([]string, error) { return env.values, env.err }

	return env
}

func (e *upkeepEnv) run(days int) {
	e.t.Helper()
	e.now = e.now.Add(time.Duration(days) * day)
	e.NoError(e.upkeep.Run(e.t.Context()))
}

// mails returns who was written to, and with what, since the last call.
func (e *upkeepEnv) mails() []emailJobConfig {
	e.t.Helper()

	var jobs []*models.Job
	e.NoError(e.db.DB().NewSelect().Model(&jobs).Where("type = 'email'").Scan(e.t.Context()))
	_, err := e.db.DB().NewDelete().Model((*models.Job)(nil)).Where("type = 'email'").Exec(e.t.Context())
	e.NoError(err)

	mails := make([]emailJobConfig, 0, len(jobs))

	for _, job := range jobs {
		raw, marshalErr := json.Marshal(job.Config)
		e.NoError(marshalErr)

		var mail emailJobConfig
		e.NoError(json.Unmarshal(raw, &mail))
		mails = append(mails, mail)
	}

	return mails
}

func (e *upkeepEnv) domain(uid string) *models.OrgDomain {
	e.t.Helper()

	domain, err := e.db.GetOrgDomain(e.t.Context(), e.org.UID, uid)
	e.NoError(err)

	return domain
}

func TestUpkeepOfADomain(t *testing.T) {
	t.Parallel()

	env := newUpkeepEnv(t)
	domain := models.NewOrgDomain(env.org.UID, "acme.com", "token")
	domain.VerifiedAt, domain.ManagedAt = &env.now, &env.now
	env.NoError(env.db.SaveOrgDomain(t.Context(), domain))

	env.values = []string{"token"}
	env.run(1)
	env.Nil(env.domain(domain.UID).FailingSince)

	// A DNS that does not answer proves nothing.
	env.values, env.err = nil, errTestDNS
	env.run(20)
	env.Nil(env.domain(domain.UID).FailingSince)
	env.Equal(models.OrgDomainError, *env.domain(domain.UID).LastCheckResult)

	env.err = nil
	env.run(1)
	env.run(2)
	env.Empty(env.mails(), "nobody is told before three days")
	env.run(1)

	mails := env.mails()
	env.Len(mails, 1)
	env.Equal([]string{"alice@acme.com"}, mails[0].To, "the owners, not the admins")
	env.Equal(email.TemplateOrgDomain, mails[0].Template)
	env.Equal(false, mails[0].TemplateData["Lost"])
	env.Equal(env.now.Add(11*day).Format(time.RFC3339), mails[0].TemplateData["Deadline"])
	env.Equal("https://solidping.acme.com/d/orgs/acme/organization/identity-provider",
		mails[0].TemplateData["SettingsURL"])

	env.run(10)
	env.Empty(env.mails(), "one warning")
	env.NotNil(env.domain(domain.UID).VerifiedAt)

	env.run(1)
	lost := env.domain(domain.UID)
	env.Nil(lost.VerifiedAt)
	env.Nil(lost.ManagedAt)

	mails = env.mails()
	env.Len(mails, 1)
	env.Equal(true, mails[0].TemplateData["Lost"])

	var events []*models.Event
	env.NoError(env.db.DB().NewSelect().Model(&events).
		Where("event_type = ?", models.EventTypeOrgDomainLost).Scan(t.Context()))
	env.Len(events, 1)
	env.Equal(true, events[0].Payload["managed"])
	env.Equal(LostRecordGone, events[0].Payload["reason"])
}

func TestUpkeepRecordComesBack(t *testing.T) {
	t.Parallel()

	env := newUpkeepEnv(t)
	domain := models.NewOrgDomain(env.org.UID, "acme.com", "token")
	domain.VerifiedAt = &env.now
	env.NoError(env.db.SaveOrgDomain(t.Context(), domain))

	env.values = []string{"something else"}
	env.run(1)
	env.run(3)
	env.Len(env.mails(), 1)

	env.values = []string{"token"}
	env.run(1)

	// The count starts again.
	env.values = nil
	env.run(1)
	env.run(2)
	env.Empty(env.mails())
	env.NotNil(env.domain(domain.UID).VerifiedAt)
}

func TestUpkeepLateNeverReleasesWithoutAWarning(t *testing.T) {
	t.Parallel()

	env := newUpkeepEnv(t)
	domain := models.NewOrgDomain(env.org.UID, "acme.com", "token")
	domain.VerifiedAt = &env.now
	env.NoError(env.db.SaveOrgDomain(t.Context(), domain))

	env.run(1)
	env.run(60)
	env.NotNil(env.domain(domain.UID).VerifiedAt)
	env.Equal(false, env.mails()[0].TemplateData["Lost"])
}

func TestUpkeepOfASecret(t *testing.T) {
	t.Parallel()

	env := newUpkeepEnv(t)
	secret := "sealed"
	connection := models.NewSSOConnection(env.org.UID, "Entra ID")
	connection.Settings = &models.SSOSettings{SecretExpiresOn: "2027-03-01"}
	connection.ClientSecret = &secret
	env.NoError(env.db.SaveSSOConnection(t.Context(), connection))

	sent := map[string]bool{}

	for env.now.Before(time.Date(2027, 3, 5, 0, 0, 0, 0, time.UTC)) {
		env.run(1)

		for _, mail := range env.mails() {
			env.Equal(email.TemplateSSOSecret, mail.Template)
			env.Equal("2027-03-01T00:00:00Z", mail.TemplateData["ExpiresOn"])
			sent[env.now.Format(time.DateOnly)] = true
		}
	}

	env.Equal(map[string]bool{"2027-01-30": true, "2027-02-22": true, "2027-02-28": true}, sent)
}

func TestUpkeepOfTheSecretOfTheServer(t *testing.T) {
	t.Parallel()

	env := newUpkeepEnv(t)
	admin := models.NewUser("root@acme.com")
	env.NoError(env.db.CreateUser(t.Context(), admin))

	superAdmin, secret := true, "sealed"
	env.NoError(env.db.UpdateUser(t.Context(), admin.UID, &models.UserUpdate{SuperAdmin: &superAdmin}))

	connection := models.NewSSOConnection("", "Keycloak")
	connection.Settings = &models.SSOSettings{SecretExpiresOn: "2027-01-12"}
	connection.ClientSecret = &secret
	env.NoError(env.db.SaveSSOConnection(t.Context(), connection))

	env.run(1)

	mails := env.mails()
	env.Len(mails, 1)
	env.Equal([]string{"root@acme.com"}, mails[0].To)
	env.Equal("https://solidping.acme.com/d/orgs/default/server/auth", mails[0].TemplateData["SettingsURL"])
}
