// Package heartbeattext words the alert of a heartbeat whose signal did not
// come by its deadline, or whose run lasts too long (spec 2027-01-01-07).
package heartbeattext

import (
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/heartbeatschedule"
	"github.com/fclairamb/solidping/server/internal/i18n"
)

const clockLayout = "15:04"

// Keys of an incident's details that hold a copy of a result: the newest
// failure first.
const (
	detailsLastFailure = "last_failure"
	detailsFirstResult = "first_result"
	snapshotOutput     = "output"
)

// IncidentReason is the cause of an incident in the reader's language when the
// incident comes from a missed deadline, and the cause it recorded otherwise.
func IncidentReason(loc i18n.Locale, incident *models.Incident) string {
	if incident != nil {
		if reason := Reason(loc, newestOutput(incident.Details)); reason != "" {
			return reason
		}
	}

	return incident.FailureReason()
}

// newestOutput is the output of the newest failure kept in the details.
func newestOutput(details models.JSONMap) map[string]any {
	for _, key := range []string{detailsLastFailure, detailsFirstResult} {
		if snapshot := asMap(details[key]); snapshot != nil {
			return asMap(snapshot[snapshotOutput])
		}
	}

	return nil
}

// asMap reads a JSON object, as stored or as built in memory.
func asMap(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case models.JSONMap:
		return typed
	default:
		return nil
	}
}

// Reason words the output of a row written at a deadline: what was expected or
// running, the last signal and the next one. Times are in the timezone of the
// check. It is "" for any other output, and has no final period: the texts
// around it add their own.
func Reason(loc i18n.Locale, output map[string]any) string {
	deadline, ok := timeOf(output, heartbeatschedule.KeyDeadlineAt)
	if !ok {
		return ""
	}

	zone, _ := output[heartbeatschedule.KeyTimezone].(string)
	loc = loc.InZone(zone)
	withZone := func(at time.Time) string { return loc.WeekdayTime(at) + " (" + loc.Timezone() + ")" }

	var sentences []string

	startedAt, isRun := timeOf(output, heartbeatschedule.KeyRunStarted)
	expectedAt, hasExpected := timeOf(output, heartbeatschedule.KeyExpectedAt)

	switch {
	case isRun:
		sentences = append(sentences, loc.T("incident.heartbeat.tooLong",
			"at", withZone(startedAt), "limit", spell(loc, deadline.Sub(startedAt))))
	case hasExpected:
		sentences = append(sentences,
			loc.T("incident.heartbeat.expected", "at", withZone(expectedAt)), nothing(loc, expectedAt, deadline))
	default:
		return ""
	}

	if last, received := timeOf(output, heartbeatschedule.KeyLastSignalAt); !received {
		sentences = append(sentences, loc.T("incident.heartbeat.never"))
	} else if !isRun {
		sentences = append(sentences, loc.T("incident.heartbeat.last", "at", loc.WeekdayTime(last)))
	}

	if next, known := timeOf(output, heartbeatschedule.KeyNextExpectedAt); known {
		sentences = append(sentences, loc.T("incident.heartbeat.next", "at", loc.WeekdayTime(next)))
	}

	return strings.TrimRight(strings.Join(sentences, " "), ".。")
}

func nothing(loc i18n.Locale, expectedAt, deadline time.Time) string {
	grace := deadline.Sub(expectedAt)
	if grace <= 0 {
		return loc.T("incident.heartbeat.nothingNoGrace")
	}

	expectedAt, deadline = expectedAt.In(loc.Location()), deadline.In(loc.Location())
	if expectedAt.YearDay() != deadline.YearDay() {
		return loc.T("incident.heartbeat.nothingBy", "at", loc.WeekdayTime(deadline), "grace", spell(loc, grace))
	}

	return loc.T("incident.heartbeat.nothingAt", "time", deadline.Format(clockLayout), "grace", spell(loc, grace))
}

// spell writes a length of time in full in English, with the units of the
// catalog elsewhere.
func spell(loc i18n.Locale, span time.Duration) string {
	if loc.Lang() != i18n.LangEnglish {
		return loc.Duration(span)
	}

	units := strings.NewReplacer("d", " day", "h", " hour", "m", " minute", "s", " second")
	words := strings.Fields(loc.Duration(span))

	for i, word := range words {
		words[i] = units.Replace(word)
		if !strings.HasPrefix(words[i], "1 ") {
			words[i] += "s"
		}
	}

	return strings.Join(words, " ")
}

func timeOf(output map[string]any, key string) (time.Time, bool) {
	raw, _ := output[key].(string)

	at, err := time.Parse(time.RFC3339, raw)

	return at, err == nil
}
