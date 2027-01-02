package alerts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
)

func parseFixture(t *testing.T, name string) *incidents.SourceAlert {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	require.NoError(t, err)

	return parse(t, string(body))
}

// TestParseRecordedPayloads reads what the tools really sent with the
// configuration of the page of a source: Alertmanager 0.35.1, Grafana 13.4.1
// and OpenObserve 1.3.0. Datadog's are written from its documentation.
func TestParseRecordedPayloads(t *testing.T) {
	t.Parallel()

	for tool, want := range map[string]incidents.SourceAlert{
		"alertmanager": {
			Key: `{}:{alertname="HighLatency", service="api"}`, Title: "HighLatency on api",
			Description: "Seen on api-1", AlertCount: 1,
		},
		"grafana": {
			Key:        `{}:{alertname="High error rate", grafana_folder="acme"}`,
			Title:      "[FIRING:1] High error rate acme (api)",
			AlertCount: 1, ExternalURL: "http://localhost:3000/",
		},
		"datadog": {
			Key: "6254180217309426915", Title: "[Triggered] [Memory Alert]",
			Description: "The memory of db-1 is almost full. @webhook-solidping",
			ExternalURL: "https://app.datadoghq.com/event/jump_to?event_id=123456",
		},
		"openobserve": {Key: "3OJdCaMTRp7mmeNav8Y9iO7IM26", Title: "app_errors_on"},
	} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			start, end := parseFixture(t, tool+"_firing"), parseFixture(t, tool+"_resolved")
			r.False(start.Ended)
			r.True(end.Ended)
			r.Equal(want.Key, start.Key)
			r.Equal(start.Key, end.Key, "the end has to find the incident of the start")
			r.Equal(want.Title, start.Title)
			r.Equal(want.AlertCount, start.AlertCount)
			r.Len(start.Alerts, want.AlertCount)
			r.NotEmpty(start.ExternalURL)

			if want.Description != "" {
				r.Equal(want.Description, start.Description)
			}

			if want.ExternalURL != "" {
				r.Equal(want.ExternalURL, start.ExternalURL)
			}
		})
	}
}

func TestParseRecordedGroup(t *testing.T) {
	t.Parallel()

	group := parseFixture(t, "alertmanager_group")
	require.Equal(t, 20, group.AlertCount)
	require.Len(t, group.Alerts, 20)
	require.Equal(t, "NodeDown on web", group.Title)
}

// OpenObserve without "Notify on recovery" leaves {episode_id} empty: the
// title is the key, so a reminder updates the same incident.
func TestParseRecordedOpenObserveWithoutRecovery(t *testing.T) {
	t.Parallel()

	alert := parseFixture(t, "openobserve_no_recovery")
	require.Equal(t, "app_errors_off", alert.Title)
	require.Equal(t, alert.Title, alert.Key)
	require.False(t, alert.Ended)
}
