package watchdog_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/watchdog"
)

const officeRegion = "@office"

// chosenAgent inserts an agent of the office location that runs docker and
// icmp checks and cannot ping, seen just now unless change says otherwise.
func (e *testEnv) chosenAgent(t *testing.T, name string, change func(*models.Agent)) *models.Agent {
	t.Helper()

	now := time.Now()
	agent := models.NewAgent(e.org.UID, officeRegion, name, "ed-"+uuid.NewString(), "age1test", "fp")
	agent.LastSeenAt = &now
	agent.Description = &models.AgentDescription{CheckTypes: []string{"docker", "icmp"}}

	if change != nil {
		change(agent)
	}

	_, err := e.db.DB().NewInsert().Model(agent).Exec(t.Context())
	require.NoError(t, err)

	return agent
}

// staleOfficeCheck creates a stale check of the office location, with its job.
func (e *testEnv) staleOfficeCheck(t *testing.T, slug, checkType string, change func(*models.Check)) *models.Check {
	t.Helper()

	check := models.NewCheck(e.org.UID, slug, checkType)
	check.Regions = []string{officeRegion}

	if change != nil {
		change(check)
	}

	require.NoError(t, e.db.CreateCheck(t.Context(), check))

	_, err := e.db.DB().NewDelete().Model((*models.CheckJob)(nil)).Where("check_uid = ?", check.UID).Exec(t.Context())
	require.NoError(t, err)

	region := officeRegion
	scheduled := time.Now().Add(time.Hour)
	_, err = e.db.DB().NewInsert().Model(&models.CheckJob{
		UID: uuid.NewString(), OrganizationUID: e.org.UID, CheckUID: check.UID, Region: &region,
		Type: checkType, ScheduledAt: &scheduled, UpdatedAt: time.Now(),
	}).Exec(t.Context())
	require.NoError(t, err)

	e.markStale(t, check.UID)

	return check
}

func onAgent(agent *models.Agent) func(*models.Check) {
	return func(check *models.Check) { check.AgentUID = &agent.UID }
}

func bySubject(anomalies []watchdog.Anomaly, subject string) *watchdog.Anomaly {
	for i := range anomalies {
		if anomalies[i].Detector == watchdog.DetectorStaleChecks && anomalies[i].Subject == subject {
			return &anomalies[i]
		}
	}

	return nil
}

// Another agent of the location being awake explains nothing for a check with a
// chosen agent: only that one may claim it.
func TestStaleChecksDetector_ChosenAgentCannotRun(t *testing.T) {
	t.Parallel()

	sealed := "not an envelope"
	past := time.Now().Add(-time.Hour)

	tests := []struct {
		name      string
		checkType string
		agent     func(*models.Agent)
		check     func(*models.Check)
		dropRow   bool
		cause     string
	}{
		{name: "type", checkType: "ssh", cause: `the agent "board" chosen for it cannot run ssh checks`},
		{
			name: "offline", checkType: "docker", cause: `the agent "board" chosen for it is offline`,
			agent: func(agent *models.Agent) { agent.LastSeenAt = &past },
		},
		{
			name: "revoked", checkType: "docker", cause: `the agent "board" chosen for it is revoked`,
			agent: func(agent *models.Agent) { agent.Status = models.AgentStatusRevoked },
		},
		{
			name: "deleted", checkType: "docker", cause: `the agent "board" chosen for it is deleted`,
			agent: func(agent *models.Agent) { agent.DeletedAt = &past },
		},
		{name: "no row", checkType: "docker", dropRow: true, cause: "chosen for it is deleted"},
		{name: "icmp", checkType: "icmp", cause: `the agent "board" chosen for it cannot send ICMP pings`},
		{
			name: "secrets", checkType: "docker", cause: `the agent "board" chosen for it cannot read its secrets`,
			check: func(check *models.Check) { check.ConfigSealed = &sealed },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			env := newTestEnv(t)
			env.watchdog.SetNow(time.Now)
			env.insertOrgAgentSeen(t, officeRegion, time.Now(), nil)

			agent := env.chosenAgent(t, "board", tt.agent)
			env.staleOfficeCheck(t, "nas", tt.checkType, func(check *models.Check) {
				check.AgentUID = &agent.UID

				if tt.check != nil {
					tt.check(check)
				}
			})

			if tt.dropRow {
				_, err := env.db.DB().NewDelete().Model(agent).WherePK().Exec(t.Context())
				r.NoError(err)
			}

			report := env.watchdog.Evaluate(t.Context(), enabledConfig())
			r.Empty(report.Failed)
			r.Nil(bySubject(report.Anomalies, watchdog.SubjectStaleChecks))
			r.Zero(report.StaleChecks)

			anomaly := bySubject(report.Anomalies, watchdog.SubjectStaleChecksChosenAgent)
			r.NotNil(anomaly)
			r.Equal(watchdog.SeverityInfo, anomaly.Severity)
			r.Equal(1, anomaly.Count)
			r.Contains(anomaly.Detail, "- acme/nas: the agent ")
			r.Contains(anomaly.Detail, tt.cause)
			r.Contains(anomaly.Remediation, "relay")
			r.Empty(report.Filtered(watchdog.SeverityWarning).Anomalies)
		})
	}
}

// Positive controls, and one of each in the same run.
func TestStaleChecksDetector_AbleOrAnyAgentStaysUnexplained(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	env := newTestEnv(t)
	env.watchdog.SetNow(time.Now)
	env.insertOrgAgentSeen(t, officeRegion, time.Now(), nil)

	able := env.chosenAgent(t, "nas", nil)
	env.staleOfficeCheck(t, "able", "docker", onAgent(able))

	report := env.watchdog.Evaluate(t.Context(), enabledConfig())
	r.Empty(report.Failed)
	r.NotNil(bySubject(report.Anomalies, watchdog.SubjectStaleChecks))
	r.Nil(bySubject(report.Anomalies, watchdog.SubjectStaleChecksChosenAgent))

	env.staleOfficeCheck(t, "any", "docker", nil)
	report = env.watchdog.Evaluate(t.Context(), enabledConfig())
	r.Equal(2, report.StaleChecks)

	unable := env.chosenAgent(t, "board", nil)
	for _, slug := range []string{"one", "two", "three", "four"} {
		env.staleOfficeCheck(t, slug, "ssh", onAgent(unable))
	}

	report = env.watchdog.Evaluate(t.Context(), enabledConfig())
	r.Equal(2, bySubject(report.Anomalies, watchdog.SubjectStaleChecks).Count)
	blamed := bySubject(report.Anomalies, watchdog.SubjectStaleChecksChosenAgent)
	r.Equal(4, blamed.Count)
	r.Contains(blamed.Detail, "- and 1 more")
	r.Contains(blamed.Headline, "These checks")
	r.Equal(2, report.StaleChecks, "only the unexplained ones are counted")
}

type emptyRegionHealth struct{}

func (emptyRegionHealth) RegionHealth(context.Context) (*checks.RegionHealthReport, error) {
	return &checks.RegionHealthReport{GeneratedAt: time.Now()}, nil
}

// Without the agents, the detector fails rather than guess.
func TestStaleChecksDetector_FailsWhenAgentsCannotBeRead(t *testing.T) {
	t.Parallel()

	for _, table := range []string{"agents", "workers"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			env := newTestEnv(t)

			// No description: the capabilities come from the worker row.
			agent := env.chosenAgent(t, "nas", func(agent *models.Agent) { agent.Description = nil })
			env.staleOfficeCheck(t, "web", "docker", onAgent(agent))

			_, err := env.db.DB().ExecContext(t.Context(), "ALTER TABLE "+table+" RENAME TO gone")
			r.NoError(err)

			service := watchdog.NewService(env.db, emptyRegionHealth{})
			report := service.Evaluate(t.Context(), enabledConfig())
			r.Contains(report.Failed, watchdog.DetectorStaleChecks)
			r.Nil(findAnomaly(report.Anomalies, watchdog.DetectorStaleChecks))
		})
	}
}
