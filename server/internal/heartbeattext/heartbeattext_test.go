package heartbeattext_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeattext"
	"github.com/fclairamb/solidping/server/internal/i18n"
)

func locale(lang string) i18n.Locale {
	return i18n.New(lang, "Asia/Tokyo").WithClock(func() time.Time {
		return time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	})
}

func missed() models.JSONMap {
	return models.JSONMap{
		"message": "Heartbeat missed", "timezone": "Europe/Paris",
		"expectedAt": "2027-01-05T03:15:00+01:00", "deadlineAt": "2027-01-05T03:45:00+01:00",
		"lastSignalAt": "2027-01-04T02:16:00Z", "nextExpectedAt": "2027-01-06T03:15:00+01:00",
	}
}

func with(output models.JSONMap, changes models.JSONMap) models.JSONMap {
	for key, value := range changes {
		if value == nil {
			delete(output, key)
		} else {
			output[key] = value
		}
	}

	return output
}

func TestReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		lang   string
		output models.JSONMap
		want   string
	}{
		{
			"missed", "en", missed(),
			"Expected Tuesday 5 January at 03:15 (Europe/Paris). " +
				"Nothing received at 03:45, after 30 minutes of grace. " +
				"Last signal: Monday 4 January at 03:16. Next signal expected: Wednesday 6 January at 03:15",
		},
		{
			"in French", "fr", missed(),
			"Attendu mardi 5 janvier à 03:15 (Europe/Paris). Rien reçu à 03:45, après 30\u00a0min de tolérance. " +
				"Dernier signal : lundi 4 janvier à 03:16. Prochain signal attendu : mercredi 6 janvier à 03:15",
		},
		{
			"in Russian, with a declined month", "ru", with(missed(), models.JSONMap{"lastSignalAt": nil}),
			"Ожидалось: вторник, 5 янв., 03:15 (Europe/Paris). К 03:45 ничего не получено, " +
				"после 30 мин допустимой задержки. Сигналов ещё не было. " +
				"Следующий сигнал ожидается: среда, 6 янв., 03:15",
		},
		{
			"never received, another year", "en", with(missed(), models.JSONMap{
				"lastSignalAt": nil, "nextExpectedAt": "2028-01-05T03:15:00+01:00",
			}),
			"Expected Tuesday 5 January at 03:15 (Europe/Paris). " +
				"Nothing received at 03:45, after 30 minutes of grace. No signal was ever received. " +
				"Next signal expected: Wednesday 5 January 2028 at 03:15",
		},
		{
			"the grace ends another day", "en", with(missed(), models.JSONMap{
				"deadlineAt": "2027-01-06T04:16:00+01:00", "lastSignalAt": nil, "nextExpectedAt": nil,
			}),
			"Expected Tuesday 5 January at 03:15 (Europe/Paris). Nothing received by Wednesday 6 January at 04:16, " +
				"after 1 day 1 hour of grace. No signal was ever received",
		},
		{
			"no grace", "en", with(missed(), models.JSONMap{
				"deadlineAt": "2027-01-05T03:15:00+01:00", "lastSignalAt": nil, "nextExpectedAt": nil,
			}),
			"Expected Tuesday 5 January at 03:15 (Europe/Paris). Nothing received. No signal was ever received",
		},
		{
			"a run too long", "en", with(missed(), models.JSONMap{
				"expectedAt": nil, "runStarted": "2027-01-05T03:16:00+01:00",
				"lastSignalAt": "2027-01-05T03:16:00+01:00", "deadlineAt": "2027-01-05T04:46:00+01:00",
			}),
			"The run started Tuesday 5 January at 03:16 (Europe/Paris) and was not finished after 1 hour 30 minutes. " +
				"Next signal expected: Wednesday 6 January at 03:15",
		},
		{"another output", "en", models.JSONMap{"message": "Heartbeat overdue"}, ""},
		{"a deadline alone", "en", models.JSONMap{"deadlineAt": "2027-01-05T03:45:00+01:00"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, heartbeattext.Reason(locale(tt.lang), tt.output))
		})
	}
}

func TestIncidentReason(t *testing.T) {
	t.Parallel()

	incident := &models.Incident{Details: models.JSONMap{
		"failure_reason": "HTTP 503", "first_result": models.JSONMap{"output": missed()},
	}}
	require.Contains(t, heartbeattext.IncidentReason(locale("fr"), incident), "Attendu mardi 5 janvier")

	// As stored, and with a relapse for another reason.
	raw, err := json.Marshal(incident.Details)
	require.NoError(t, err)

	stored := &models.Incident{}
	require.NoError(t, json.Unmarshal(raw, &stored.Details))
	require.Contains(t, heartbeattext.IncidentReason(locale("en"), stored), "Expected Tuesday")

	stored.Details["last_failure"] = map[string]any{"output": map[string]any{"error": "disk full"}}
	require.Equal(t, "HTTP 503", heartbeattext.IncidentReason(locale("en"), stored))
	require.Empty(t, heartbeattext.IncidentReason(locale("en"), nil))
}
