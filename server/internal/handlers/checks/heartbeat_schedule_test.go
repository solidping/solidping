package checks_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/cronexpr"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

// Spec 2027-01-01-07: a heartbeat that follows a cron expression, over the API,
// the documents and the versions. A heartbeat cannot be a template.

func cronReq(slug string) checks.CreateCheckRequest {
	return checks.CreateCheckRequest{
		Name: slug, Slug: slug, Type: "heartbeat", Config: map[string]any{},
		Schedule:     &checks.CheckSchedule{Cron: "15 3 * * 1-5", Timezone: "Europe/Paris"},
		GraceSeconds: intPtrT(1800), MaxRunSeconds: intPtrT(3600),
	}
}

func intPtrT(value int) *int { return &value }

func setInt(value int) checks.OptionalInt { return checks.OptionalInt{Set: true, Value: &value} }

func storedCheck(t *testing.T, dbSvc db.Service, orgUID, slug string) *models.Check {
	t.Helper()

	check, err := dbSvc.GetCheckByUidOrSlug(t.Context(), orgUID, slug)
	require.NoError(t, err)

	return check
}

// requireRefusal checks the field a refusal names.
func requireRefusal(t *testing.T, err error, field string) {
	t.Helper()

	require.Error(t, err)

	configErr := checkerdef.IsConfigError(err)
	require.NotNil(t, configErr, "want a field error, got %v", err)
	require.Equal(t, field, configErr.Parameter)
}

func TestHeartbeatSchedule_Create(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, org := setupApplyService(t, true)

	created, err := svc.CreateCheck(t.Context(), org.Slug, cronReq("backup"))
	r.NoError(err)
	r.Equal(&checks.CheckSchedule{Cron: "15 3 * * 1-5", Timezone: "Europe/Paris"}, created.Schedule)
	r.Equal(1800, *created.GraceSeconds)
	r.Equal(3600, *created.MaxRunSeconds)
	r.Equal("72:00:00", *created.Period, "the longest time between two occurrences")
	r.Zero(created.ConfirmationPeriodSeconds)
	r.Zero(created.RecoveryPeriodSeconds)

	r.NotNil(created.Heartbeat)
	r.True(created.Heartbeat.ExpectedAt.After(time.Now().Add(time.Hour)), "at least one hour to set up the job")
	r.Equal(30*time.Minute, created.Heartbeat.DeadlineAt.Sub(*created.Heartbeat.ExpectedAt))
	r.Nil(created.Heartbeat.LastBeatAt)
	r.Nil(created.Heartbeat.RunStartedAt)

	stored := storedCheck(t, dbSvc, org.UID, "backup")
	r.NotNil(stored.ExpectedAt)

	jobs, err := dbSvc.ListCheckJobsByCheckUID(t.Context(), stored.UID)
	r.NoError(err)
	r.Len(jobs, 1)
}

func TestHeartbeatSchedule_TimezoneDefaultsToUTC(t *testing.T) {
	t.Parallel()
	svc, _, org := setupApplyService(t, true)

	req := cronReq("backup")
	req.Schedule = &checks.CheckSchedule{Cron: " @daily "}
	created, err := svc.CreateCheck(t.Context(), org.Slug, req)
	require.NoError(t, err)
	require.Equal(t, &checks.CheckSchedule{Cron: "@daily", Timezone: "UTC"}, created.Schedule)
	require.Equal(t, "24:00:00", *created.Period)
}

func TestHeartbeatSchedule_Refusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		edit  func(*checks.CreateCheckRequest)
		field string
	}{
		{"a broken cron", func(r *checks.CreateCheckRequest) { r.Schedule.Cron = "61 * * * *" }, "schedule.cron"},
		{
			"a cron over the limit",
			func(r *checks.CreateCheckRequest) { r.Schedule.Cron = overlongCron() }, "schedule.cron",
		},
		{"no cron", func(r *checks.CreateCheckRequest) { r.Schedule.Cron = "" }, "schedule.cron"},
		{
			"an unknown timezone",
			func(r *checks.CreateCheckRequest) { r.Schedule.Timezone = "Mars/Olympus" }, "schedule.timezone",
		},
		{"a schedule and a period", func(r *checks.CreateCheckRequest) { r.Period = strPtr("1h") }, "period"},
		{"a grace as long as the shortest gap", func(r *checks.CreateCheckRequest) {
			r.GraceSeconds = intPtrT(24 * 3600)
		}, "graceSeconds"},
		{"a negative grace", func(r *checks.CreateCheckRequest) { r.GraceSeconds = intPtrT(-1) }, "graceSeconds"},
		{"an empty run", func(r *checks.CreateCheckRequest) { r.MaxRunSeconds = intPtrT(0) }, "maxRunSeconds"},
		{"a confirmation", func(r *checks.CreateCheckRequest) {
			r.ConfirmationPeriodSeconds = intPtrT(120)
		}, "confirmationPeriodSeconds"},
		{"a recovery", func(r *checks.CreateCheckRequest) {
			r.RecoveryPeriodSeconds = intPtrT(120)
		}, "recoveryPeriodSeconds"},
		{"a recovery with a grace alone", func(r *checks.CreateCheckRequest) {
			r.Schedule, r.RecoveryPeriodSeconds = nil, intPtrT(120)
		}, "recoveryPeriodSeconds"},
		{"a schedule on another type", func(r *checks.CreateCheckRequest) {
			r.Type, r.Config = "http", map[string]any{"url": "https://acme.com"}
			r.GraceSeconds, r.MaxRunSeconds = nil, nil
		}, "schedule"},
		{"a grace on another type", func(r *checks.CreateCheckRequest) {
			r.Type, r.Config = "http", map[string]any{"url": "https://acme.com"}
			r.Schedule, r.MaxRunSeconds = nil, nil
		}, "graceSeconds"},
		{"a run limit on another type", func(r *checks.CreateCheckRequest) {
			r.Type, r.Config = "http", map[string]any{"url": "https://acme.com"}
			r.Schedule, r.GraceSeconds = nil, nil
		}, "maxRunSeconds"},
	}

	svc, _, org := setupApplyService(t, true)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := cronReq("refused")
			tt.edit(&req)

			_, err := svc.CreateCheck(t.Context(), org.Slug, req)
			requireRefusal(t, err, tt.field)

			// The validation says the same, before any write.
			period := ""
			if req.Period != nil {
				period = *req.Period
			}

			response, err := svc.ValidateCheck(t.Context(), org.Slug, &checks.ValidateCheckRequest{
				Type: req.Type, Config: req.Config, Period: period, Schedule: req.Schedule,
				GraceSeconds: req.GraceSeconds, MaxRunSeconds: req.MaxRunSeconds,
				ConfirmationPeriodSeconds: req.ConfirmationPeriodSeconds, RecoveryPeriodSeconds: req.RecoveryPeriodSeconds,
			})
			require.NoError(t, err)
			require.False(t, response.Valid)

			names := make([]string, 0, len(response.Fields))
			for _, field := range response.Fields {
				names = append(names, field.Name)
			}

			require.Contains(t, names, tt.field)
		})
	}
}

// overlongCron is valid but for its length, one byte over the limit.
func overlongCron() string {
	return strings.Repeat("0", cronexpr.MaxLength+1-len(" 0 * * *")) + " 0 * * *"
}

func TestHeartbeatSchedule_OverlongCronIsNotStored(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, org := setupApplyService(t, true)
	ctx := t.Context()
	overlong := &checks.CheckSchedule{Cron: overlongCron()}

	req := cronReq("backup")
	req.Schedule = overlong
	_, err := svc.CreateCheck(ctx, org.Slug, req)
	requireRefusal(t, err, "schedule.cron")
	r.ErrorContains(err, "the limit is 256")
	r.NotContains(err.Error(), "000", "the expression is not repeated")

	stored, _, err := dbSvc.ListChecks(ctx, org.UID, &models.ListChecksFilter{})
	r.NoError(err)
	r.Empty(stored)

	// An existing check keeps its schedule.
	_, err = svc.CreateCheck(ctx, org.Slug, cronReq("backup"))
	r.NoError(err)
	_, err = svc.UpdateCheck(ctx, org.Slug, "backup", &checks.UpdateCheckRequest{
		Schedule: checks.OptionalSchedule{Set: true, Value: overlong},
	})
	requireRefusal(t, err, "schedule.cron")
	r.Equal("15 3 * * 1-5", *storedCheck(t, dbSvc, org.UID, "backup").CronExpression)
}

// A server built between two releases may have stored an expression over the
// limit: the check shows without its times, the list works, and a new schedule
// repairs it.
func TestHeartbeatSchedule_OverlongCronAlreadyStored(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, org := setupApplyService(t, true)
	ctx := t.Context()

	for _, slug := range []string{"backup", "healthy"} {
		_, err := svc.CreateCheck(ctx, org.Slug, cronReq(slug))
		r.NoError(err)
	}

	_, err := dbSvc.DB().NewUpdate().Model((*models.Check)(nil)).
		Set("cron_expression = ?", overlongCron()).
		Where("uid = ?", storedCheck(t, dbSvc, org.UID, "backup").UID).Exec(ctx)
	r.NoError(err)

	list, err := svc.ListChecks(ctx, org.Slug, checks.ListChecksOptions{Limit: 10})
	r.NoError(err)
	r.Len(list.Data, 2)

	for i := range list.Data {
		check := &list.Data[i]
		r.NotNil(check.Heartbeat)
		r.Equal(*check.Slug == "healthy", check.Heartbeat.ExpectedAt != nil, *check.Slug)
		r.Equal(*check.Slug == "healthy", check.Heartbeat.DeadlineAt != nil, *check.Slug)
	}

	repaired, err := svc.UpdateCheck(ctx, org.Slug, "backup", &checks.UpdateCheckRequest{
		Schedule: checks.OptionalSchedule{Set: true, Value: &checks.CheckSchedule{Cron: "15 3 * * 1-5"}},
	})
	r.NoError(err)
	r.NotNil(repaired.Heartbeat.ExpectedAt)
}

func TestHeartbeatSchedule_SwitchInBothDirections(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, org := setupApplyService(t, true)
	ctx := t.Context()

	_, err := svc.CreateCheck(ctx, org.Slug, checks.CreateCheckRequest{
		Name: "job", Slug: "job", Type: "heartbeat", Config: map[string]any{}, Period: strPtr("1h"),
		ConfirmationPeriodSeconds: intPtrT(300),
	})
	r.NoError(err)

	patch := func(body string) (checks.CheckResponse, error) {
		var req checks.UpdateCheckRequest
		r.NoError(json.Unmarshal([]byte(body), &req))

		return svc.UpdateCheck(ctx, org.Slug, "job", &req)
	}

	updated, err := patch(`{"schedule":{"cron":"0 6 * * *","timezone":"Europe/Paris"},"graceSeconds":600}`)
	r.NoError(err)
	r.Equal("24:00:00", *updated.Period)
	r.Zero(updated.ConfirmationPeriodSeconds)
	first := storedCheck(t, dbSvc, org.UID, "job")
	r.NotNil(first.ExpectedAt)

	// The evaluator takes the job at once, to put it at its deadline.
	jobs, err := dbSvc.ListCheckJobsByCheckUID(ctx, first.UID)
	r.NoError(err)
	r.WithinDuration(time.Now(), *jobs[0].ScheduledAt, time.Minute)

	_, err = patch(`{"period":"01:00:00"}`)
	requireRefusal(t, err, "period")
	_, err = patch(`{"schedule":null}`)
	requireRefusal(t, err, "period")
	_, err = patch(`{"confirmationPeriodSeconds":60}`)
	requireRefusal(t, err, "confirmationPeriodSeconds")
	_, err = patch(`{"schedule":{"cron":"*/5 * * * *"}}`)
	requireRefusal(t, err, "graceSeconds")

	// What the request does not name stays, and so does the occurrence awaited.
	updated, err = patch(`{"maxRunSeconds":60,"name":"Renamed"}`)
	r.NoError(err)
	r.Equal(600, *updated.GraceSeconds)
	r.Equal(60, *updated.MaxRunSeconds)
	r.Equal(first.ExpectedAt.Unix(), storedCheck(t, dbSvc, org.UID, "job").ExpectedAt.Unix())

	updated, err = patch(`{"schedule":{"cron":"0 7 * * *","timezone":"Europe/Paris"}}`)
	r.NoError(err)
	r.NotEqual(first.ExpectedAt.Unix(), updated.Heartbeat.ExpectedAt.Unix())

	// Back to an interval: the grace still decides the mode.
	updated, err = patch(`{"schedule":null,"period":"01:00:00"}`)
	r.NoError(err)
	r.Nil(updated.Schedule)
	r.Equal("01:00:00", *updated.Period)
	r.Zero(updated.ConfirmationPeriodSeconds)
	r.Nil(storedCheck(t, dbSvc, org.UID, "job").ExpectedAt)

	updated, err = patch(`{"graceSeconds":null}`)
	r.NoError(err)
	r.Nil(updated.GraceSeconds)
	r.Positive(updated.ConfirmationPeriodSeconds, "those of a new check")
	r.Positive(updated.RecoveryPeriodSeconds)
	r.Nil(updated.Heartbeat.DeadlineAt)

	// Leaving with values keeps them.
	_, err = patch(`{"graceSeconds":60}`)
	r.NoError(err)
	updated, err = patch(`{"graceSeconds":null,"confirmationPeriodSeconds":10,"recoveryPeriodSeconds":20}`)
	r.NoError(err)
	r.Equal(10, updated.ConfirmationPeriodSeconds)
	r.Equal(20, updated.RecoveryPeriodSeconds)
}

func TestHeartbeatSchedule_NullOnAnotherTypeAsksForNothing(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)

	_, err := svc.CreateCheck(t.Context(), org.Slug, quietBaseReq("site"))
	r.NoError(err)

	var req checks.UpdateCheckRequest
	r.NoError(json.Unmarshal([]byte(`{"schedule":null,"graceSeconds":null,"maxRunSeconds":null}`), &req))
	updated, err := svc.UpdateCheck(t.Context(), org.Slug, "site", &req)
	r.NoError(err)
	r.Nil(updated.Heartbeat)

	r.Error(json.Unmarshal([]byte(`{"schedule":"daily"}`), &req))
}

func TestOptionalSchedule_RoundTrip(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`{}`, `{"schedule":null}`, `{"schedule":{"cron":"@daily","timezone":"UTC"}}`,
	} {
		var req struct {
			Schedule checks.OptionalSchedule `json:"schedule,omitzero"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &req))

		encoded, err := json.Marshal(req)
		require.NoError(t, err)
		require.JSONEq(t, body, string(encoded))
	}
}

func TestHeartbeatSchedule_Upsert(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)

	req := checks.UpsertCheckRequest{
		Name: "backup", Type: "heartbeat", Config: map[string]any{}, GraceSeconds: setInt(60),
		Schedule: checks.OptionalSchedule{Set: true, Value: &checks.CheckSchedule{Cron: "@hourly"}},
	}

	for range 2 {
		check, _, err := svc.UpsertCheck(t.Context(), org.Slug, "backup", &req)
		r.NoError(err)
		r.Equal("@hourly", check.Schedule.Cron)
		r.Equal(60, *check.GraceSeconds)
	}
}

func TestHeartbeatSchedule_ResponseOfEachState(t *testing.T) {
	t.Parallel()
	svc, dbSvc, org := setupApplyService(t, true)
	ctx := t.Context()

	_, err := svc.CreateCheck(ctx, org.Slug, cronReq("backup"))
	require.NoError(t, err)
	_, err = svc.CreateCheck(ctx, org.Slug, checks.CreateCheckRequest{
		Name: "plain", Slug: "plain", Type: "heartbeat", Config: map[string]any{}, Period: strPtr("1h"),
	})
	require.NoError(t, err)

	read := func(slug string) *checks.CheckHeartbeatResponse {
		response, getErr := svc.GetCheck(ctx, org.Slug, slug, checks.GetCheckOptions{})
		require.NoError(t, getErr)
		require.NotNil(t, response.Heartbeat)

		return response.Heartbeat
	}
	signal := func(slug string, at time.Time, status models.ResultStatus) {
		check, getErr := dbSvc.GetCheckByUidOrSlug(ctx, org.UID, slug)
		require.NoError(t, getErr)

		row := models.NewResult(org.UID, check.UID, status, 0)
		row.PeriodStart = at
		require.NoError(t, db.SaveSignal(ctx, dbSvc.DB(), row, int(status)))
	}

	require.Nil(t, read("plain").ExpectedAt, "nothing received yet, and no deadline")

	at := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	signal("plain", at, models.ResultStatusUp)
	require.Equal(t, at.Add(time.Hour).Unix(), read("plain").ExpectedAt.Unix())
	require.Nil(t, read("plain").DeadlineAt)

	signal("backup", at, models.ResultStatusRunning)
	run := read("backup")
	require.Equal(t, at.Unix(), run.RunStartedAt.Unix())
	require.Equal(t, at.Add(time.Hour).Unix(), run.DeadlineAt.Unix(), "the end of the run")

	_, err = svc.UpdateCheck(ctx, org.Slug, "backup", &checks.UpdateCheckRequest{Enabled: boolPtr(false)})
	require.NoError(t, err)
	off := read("backup")
	require.Nil(t, off.ExpectedAt)
	require.Nil(t, off.DeadlineAt)
	require.NotNil(t, off.LastBeatAt)
}

func TestHeartbeatSchedule_Clone(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, dbSvc, org := setupApplyService(t, true)

	_, err := svc.CreateCheck(t.Context(), org.Slug, cronReq("backup"))
	r.NoError(err)

	source := storedCheck(t, dbSvc, org.UID, "backup")
	r.NoError(db.FillLastSignal(t.Context(), dbSvc.DB(), source.UID, time.Now(), int(models.ResultStatusUp)))

	clone, err := svc.CloneCheck(t.Context(), org.Slug, "backup", &checks.CloneCheckRequest{})
	r.NoError(err)
	r.Equal("15 3 * * 1-5", clone.Schedule.Cron)
	r.Equal(1800, *clone.GraceSeconds)
	r.NotNil(clone.Heartbeat.ExpectedAt)
	r.Nil(clone.Heartbeat.LastBeatAt, "what was received is not copied")
}

func TestHeartbeatSchedule_RestoredVersion(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	created, err := svc.CreateCheck(ctx, org.Slug, cronReq("backup"))
	r.NoError(err)

	_, err = svc.UpdateCheck(ctx, org.Slug, "backup", &checks.UpdateCheckRequest{
		Schedule: checks.OptionalSchedule{Set: true}, Period: strPtr("02:00:00"),
		GraceSeconds: checks.OptionalInt{Set: true}, MaxRunSeconds: checks.OptionalInt{Set: true},
	})
	r.NoError(err)

	diff, err := svc.DiffCheckVersion(ctx, org.Slug, created.UID, 2, nil)
	r.NoError(err)

	fields := map[string]string{}
	for _, change := range diff.Changes {
		fields[change.Field] = change.From + " -> " + change.To
	}

	r.Equal("15 3 * * 1-5 (Europe/Paris) -> ", fields["schedule"])
	r.Equal("1800 -> ", fields["graceSeconds"])
	r.Equal("3600 -> ", fields["maxRunSeconds"])

	restored, err := svc.RestoreCheckVersion(ctx, org.Slug, created.UID, 1)
	r.NoError(err)
	r.Equal(created.Schedule, restored.Schedule)
	r.Equal(1800, *restored.GraceSeconds)
	r.Equal(3600, *restored.MaxRunSeconds)
	r.Equal("72:00:00", *restored.Period)

	restored, err = svc.RestoreCheckVersion(ctx, org.Slug, created.UID, 2)
	r.NoError(err)
	r.Nil(restored.Schedule)
	r.Equal("02:00:00", *restored.Period)
}

func TestHeartbeatSchedule_ExportThenImport(t *testing.T) {
	t.Parallel()

	for name, withPlain := range map[string]bool{"with an interval too": true, "crons only": false} {
		for _, version := range []int{checks.ExportVersionV1, checks.ExportVersionV2} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				r := require.New(t)
				svc, dbSvc, org := setupApplyService(t, true)
				ctx := t.Context()

				_, err := svc.CreateCheck(ctx, org.Slug, cronReq("backup"))
				r.NoError(err)

				if withPlain {
					_, err = svc.CreateCheck(ctx, org.Slug, checks.CreateCheckRequest{
						Name: "plain", Slug: "plain", Type: "heartbeat", Config: map[string]any{}, Period: strPtr("1h"),
					})
					r.NoError(err)
					_, err = svc.CreateCheck(ctx, org.Slug, checks.CreateCheckRequest{
						Name: "graced", Slug: "graced", Type: "heartbeat", Config: map[string]any{}, Period: strPtr("1h"),
						GraceSeconds: intPtrT(7200),
					})
					r.NoError(err)
				}

				exported, err := svc.ExportChecks(ctx, org.Slug, checks.ListChecksOptions{})
				r.NoError(err)
				exported.Version = version

				raw, err := checks.MarshalExportDocument(exported)
				r.NoError(err)
				r.Contains(string(raw), `"grace": "30m"`)
				r.Contains(string(raw), `"maxRun": "1h"`)
				r.NotContains(string(raw), "expectedAt")
				r.NotContains(string(raw), "72h")

				var document checks.ExportDocument
				r.NoError(json.Unmarshal(raw, &document))
				r.Empty(checks.ValidateDocument(&document))

				for _, dryRun := range []bool{true, false, true} {
					result, importErr := svc.ImportChecks(ctx, org.Slug, &document, dryRun)
					r.NoError(importErr)
					r.Empty(result.Errors)
					r.Zero(result.Created)
					r.Zero(result.Updated, "an empty diff")
				}

				clean := makeCleanOrg(ctx, t, dbSvc, "heartbeat-clean-org")
				result, err := svc.ImportChecks(ctx, clean.Slug, &document, false)
				r.NoError(err)
				r.Empty(result.Errors)

				imported := storedCheck(t, dbSvc, clean.UID, "backup")
				original := storedCheck(t, dbSvc, org.UID, "backup")
				r.True(imported.Equal(&original.HeartbeatSettings))
				r.Equal(original.Period, imported.Period)
			})
		}
	}
}

func TestHeartbeatSchedule_DocumentChangesTheMode(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)
	ctx := t.Context()

	_, err := svc.CreateCheck(ctx, org.Slug, cronReq("backup"))
	r.NoError(err)

	apply := func(entry string) *checks.ApplyResult {
		var document checks.ExportDocument
		r.NoError(json.Unmarshal([]byte(
			`{"version":2,"organization":"apply-org","defaults":{"period":"1m","confirmationPeriod":"2m"},`+
				`"checks":[{"name":"backup","slug":"backup","type":"heartbeat","config":{},`+entry+`}]}`), &document))

		result, applyErr := svc.ApplyChecks(ctx, org.Slug, &document, checks.ApplyOptions{})
		r.NoError(applyErr)
		r.Empty(result.Errors)

		return result
	}
	read := func() checks.CheckResponse {
		response, getErr := svc.GetCheck(ctx, org.Slug, "backup", checks.GetCheckOptions{})
		r.NoError(getErr)

		return response
	}

	// The defaults of the document do not apply to a schedule.
	apply(`"schedule":{"cron":"0 4 * * *"},"grace":"10m"`)
	r.Equal("0 4 * * *", read().Schedule.Cron)
	r.Equal(600, *read().GraceSeconds)
	r.Nil(read().MaxRunSeconds, "absent is none")
	r.Zero(read().ConfirmationPeriodSeconds)

	result := apply(`"period":"6h"`)
	r.Nil(read().Schedule)
	r.Nil(read().GraceSeconds)
	r.Equal("06:00:00", *read().Period)
	r.Equal(120, read().ConfirmationPeriodSeconds)

	changes := map[string]checks.CheckFieldChange{}
	for _, change := range result.Plan[0].Changes {
		changes[change.Field] = change
	}

	r.Equal("0 4 * * * (UTC)", changes["schedule"].From)
	r.Equal("10m", changes["grace"].From)
}

func TestHeartbeatSchedule_DocumentIssues(t *testing.T) {
	t.Parallel()

	parse := func(entry string) (*checks.ExportDocument, error) {
		var document checks.ExportDocument
		err := json.Unmarshal([]byte(`{"version":2,"organization":"acme","checks":[`+
			`{"name":"backup","slug":"backup","type":"heartbeat","config":{},`+entry+`}]}`), &document)

		return &document, err
	}

	for _, tc := range []struct{ field, entry string }{
		{"grace", `"schedule":{"cron":"*/5 * * * *"},"grace":"5m"`},
		{"maxRun", `"period":"1h","maxRun":"0s"`},
		{"schedule.cron", `"schedule":{"cron":"@reboot"}`},
		{"schedule.cron", `"schedule":{"cron":"` + overlongCron() + `"}`},
		{"period", `"schedule":{"cron":"@daily"},"period":"1h"`},
	} {
		document, err := parse(tc.entry)
		require.NoError(t, err)

		issues := checks.ValidateDocument(document)
		require.Len(t, issues, 1, tc.field)
		require.Equal(t, tc.field, issues[0].Field)
		require.Equal(t, checks.CodeInvalidSchedule, issues[0].Code)
	}

	for _, entry := range []string{`"grace":30`, `"grace":"soon"`, `"grace":"-5m"`} {
		_, err := parse(entry)
		require.Error(t, err, entry)
	}
}

func TestPreviewSchedule(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	svc, _, org := setupApplyService(t, true)

	// Friday 26 March 2027, at noon: summer time starts on the 28th.
	now := time.Date(2027, 3, 26, 12, 0, 0, 0, time.UTC)
	preview, err := svc.PreviewSchedule(t.Context(), org.Slug, &checks.SchedulePreviewRequest{
		Cron: "15 3 * * 1-5", Timezone: "Europe/Paris", GraceSeconds: 1800,
	}, now)
	r.NoError(err)
	r.Len(preview.Occurrences, 5)
	r.Equal("2027-03-29T03:15:00+02:00", preview.Occurrences[0].ExpectedAt.Format(time.RFC3339))
	r.Equal(30*time.Minute, preview.Occurrences[0].DeadlineAt.Sub(preview.Occurrences[0].ExpectedAt))
	r.Equal(24*3600, preview.ShortestGapSeconds)
	r.Equal(72*3600, preview.LongestGapSeconds)
}

func TestPreviewScheduleHTTP(t *testing.T) {
	t.Parallel()
	svc, _, org := setupApplyService(t, true)

	router := httpx.New()
	router.GET("/api/v1/orgs/:org/schedule-preview", checks.NewHandler(svc, &config.Config{}).PreviewSchedule)

	get := func(slug string, query url.Values) (int, string) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
			"/api/v1/orgs/"+slug+"/schedule-preview?"+query.Encode(), nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		return rec.Code, rec.Body.String()
	}

	code, body := get(org.Slug, url.Values{"cron": {"@daily"}, "timezone": {"Europe/Paris"}, "graceSeconds": {"60"}})
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, `"deadlineAt"`)

	for field, query := range map[string]url.Values{
		"schedule.cron":     {"cron": {"15 3 * * 1-8"}},
		"schedule.timezone": {"cron": {"@daily"}, "timezone": {"Nowhere"}},
		"graceSeconds":      {"cron": {"@daily"}, "graceSeconds": {"soon"}},
	} {
		code, body = get(org.Slug, query)
		require.Equal(t, http.StatusUnprocessableEntity, code, body)
		require.Contains(t, body, "VALIDATION_ERROR")
		require.Contains(t, body, `"`+field+`"`)
	}

	code, _ = get("nobody", url.Values{"cron": {"@daily"}})
	require.Equal(t, http.StatusNotFound, code)
}
