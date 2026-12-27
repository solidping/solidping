package checks_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifier"
	"github.com/fclairamb/solidping/server/internal/utils/clock"
)

func reputationReq(slug, provider string) checks.CreateCheckRequest {
	cfg := map[string]any{"url": "acme.com", "apiKey": "key-1"}
	if provider != "" {
		cfg["provider"] = provider
	}

	return checks.CreateCheckRequest{Type: "reputation", Slug: slug, Name: slug, Config: cfg}
}

func requireFieldError(t *testing.T, err error, field string) {
	t.Helper()

	r := require.New(t)
	r.Error(err)
	r.ErrorContains(err, field)
}

func TestReputationVirusTotalRefusedInSaaS(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	svc, org := setupDockerGateService(t, config.DeploymentModeSaaS)

	for _, regions := range [][]string{nil, {"@docker-gate-org/office"}} {
		req := reputationReq("vt-check", "virustotal")
		req.Regions = regions

		_, err := svc.CreateCheck(ctx, org.Slug, req)
		r.ErrorContains(err, "self-hosted servers only", "regions %v", regions)
	}

	// Web Risk is fine, and cannot be switched to VirusTotal afterwards.
	created, err := svc.CreateCheck(ctx, org.Slug, reputationReq("web-risk", ""))
	r.NoError(err)

	patch := map[string]any{"url": "https://acme.com/", "provider": "virustotal", "apiKey": "key-2"}
	_, err = svc.UpdateCheck(ctx, org.Slug, created.UID, &checks.UpdateCheckRequest{Config: &patch})
	r.ErrorContains(err, "self-hosted servers only")

	// Import, the document of config as code.
	doc := importOne(org.Slug, checks.ExportCheck{
		Name: "vt import", Slug: "vt-import", Type: "reputation", Enabled: true,
		Config: map[string]any{"url": "https://acme.com/", "provider": "virustotal", "apiKey": "key-1"},
	})

	for _, dryRun := range []bool{true, false} {
		result, importErr := svc.ImportChecks(ctx, org.Slug, doc, dryRun)
		r.NoError(importErr)
		r.NotEmpty(result.Errors, "dryRun %v", dryRun)
		r.Contains(result.Errors[0].Error, "self-hosted servers only")
		r.Zero(result.Created)
	}

	// The dry-run validation says the same.
	validated, err := svc.ValidateCheck(ctx, org.Slug, &checks.ValidateCheckRequest{
		Type: "reputation", Config: reputationReq("vt-check", "virustotal").Config,
	})
	r.NoError(err)
	r.False(validated.Valid)
}

func TestReputationVirusTotalAcceptedSelfHosted(t *testing.T) {
	t.Parallel()

	svc, org := setupDockerGateService(t, config.DeploymentModeSelfHosted)
	_, err := svc.CreateCheck(t.Context(), org.Slug, reputationReq("vt-check", "virustotal"))
	require.NoError(t, err)
}

func TestReputationProviderSwitchNeedsANewKey(t *testing.T) {
	t.Parallel()

	rig := newRoundTripRig(t)
	rig.svc.SetDeploymentMode(config.DeploymentModeSelfHosted)
	r := require.New(t)
	ctx := t.Context()

	created, err := rig.svc.CreateCheck(ctx, rig.org.Slug, reputationReq("rep", ""))
	r.NoError(err)

	update := func(cfg map[string]any) error {
		_, updateErr := rig.svc.UpdateCheck(ctx, rig.org.Slug, created.UID,
			&checks.UpdateCheckRequest{Config: &cfg})

		return updateErr
	}

	// The same provider keeps the key, spelled out or not, and the URL may change.
	r.NoError(update(map[string]any{"url": "https://acme.com/blog"}))
	r.NoError(update(map[string]any{"url": "https://acme.com/blog", "provider": "google-web-risk"}))

	requireFieldError(t, update(map[string]any{"url": "https://acme.com/", "provider": "virustotal"}), "apiKey")

	// Config as code, dry run and real run.
	doc := importOne(rig.org.Slug, checks.ExportCheck{
		Name: "rep", Slug: "rep", Type: "reputation", Enabled: true,
		Config: map[string]any{"url": "https://acme.com/", "provider": "virustotal"},
	})

	for _, dryRun := range []bool{true, false} {
		result, importErr := rig.svc.ImportChecks(ctx, rig.org.Slug, doc, dryRun)
		r.NoError(importErr)
		r.NotEmpty(result.Errors, "dryRun %v", dryRun)
		r.Contains(result.Errors[0].Error, "new provider")
	}

	r.NoError(update(map[string]any{"url": "https://acme.com/", "provider": "virustotal", "apiKey": "key-2"}))
}

// A check created without a confirmation period gets 0 through each create
// path and opens its incident on the first listed result.
func TestReputationDefaultConfirmationPeriod(t *testing.T) {
	t.Parallel()

	rig := newRoundTripRig(t)
	r := require.New(t)
	ctx := t.Context()

	stored := func(slug string) *models.Check {
		check, err := rig.dbSvc.GetCheckByUidOrSlug(ctx, rig.org.UID, slug)
		r.NoError(err)

		return check
	}

	_, err := rig.svc.CreateCheck(ctx, rig.org.Slug, reputationReq("api", ""))
	r.NoError(err)

	upsert := reputationReq("upsert", "")
	_, _, err = rig.svc.UpsertCheck(ctx, rig.org.Slug, "upsert", &checks.UpsertCheckRequest{
		Name: upsert.Name, Type: upsert.Type, Config: upsert.Config,
	})
	r.NoError(err)

	result, err := rig.svc.ImportChecks(ctx, rig.org.Slug, importOne(rig.org.Slug, checks.ExportCheck{
		Name: "import", Slug: "import", Type: "reputation", Enabled: true,
		Config: map[string]any{"url": "https://acme.com/", "apiKey": "key-1"},
	}), false)
	r.NoError(err)
	r.Empty(result.Errors, "%+v", result.Errors)

	for _, slug := range []string{"api", "upsert", "import"} {
		check := stored(slug)
		r.Zero(check.ConfirmationPeriodSeconds, slug)
		r.Equal(6*time.Hour, time.Duration(check.Period), slug)
	}

	explicit := reputationReq("explicit", "")
	seconds := 300
	explicit.ConfirmationPeriodSeconds = &seconds
	_, err = rig.svc.CreateCheck(ctx, rig.org.Slug, explicit)
	r.NoError(err)
	r.Equal(seconds, stored("explicit").ConfirmationPeriodSeconds)

	_, err = rig.svc.CreateCheck(ctx, rig.org.Slug, checks.CreateCheckRequest{
		Type: "http", Slug: "web", Name: "web", Config: map[string]any{"url": "https://acme.com/"},
	})
	r.NoError(err)
	r.Equal(120, stored("web").ConfirmationPeriodSeconds)

	// The first listed result opens the incident.
	incidentsSvc := incidents.NewService(rig.dbSvc,
		jobsvc.NewService(rig.dbSvc.DB(), rig.dbSvc, notifier.NewLocalEventNotifier(), nil), clock.Real{}, nil)
	check := stored("api")
	status := int(models.ResultStatusDown)

	r.NoError(incidentsSvc.ProcessCheckResult(ctx, check, &models.Result{
		UID: uuid.NewString(), OrganizationUID: rig.org.UID, CheckUID: check.UID,
		PeriodType: models.PeriodTypeRaw, PeriodStart: time.Now(), Status: &status,
	}))

	incident, err := rig.dbSvc.FindActiveIncidentByCheckUID(ctx, check.UID)
	r.NoError(err)
	r.NotNil(incident)
}
