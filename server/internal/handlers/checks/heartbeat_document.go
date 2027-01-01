package checks

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkversion"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The heartbeat fields in the documents (spec 2027-01-01-07): config as code,
// versions and templates.

// Names of the durations in a config-as-code document.
const (
	fieldGrace  = "grace"
	fieldMaxRun = "maxRun"
)

var errNegativeDuration = errors.New("a duration cannot be negative")

// DocumentDuration is a number of seconds written as a duration string, "30m".
type DocumentDuration int

// UnmarshalJSON reads the forms every duration of a document accepts.
func (d *DocumentDuration) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("a duration is a string such as \"30m\": %w", err)
	}

	seconds, err := durationStringToSeconds(raw)
	if err != nil {
		return err
	}

	if seconds < 0 {
		return fmt.Errorf("%w: %q", errNegativeDuration, raw)
	}

	*d = DocumentDuration(seconds)

	return nil
}

// MarshalJSON writes the shortest single-unit form.
func (d DocumentDuration) MarshalJSON() ([]byte, error) {
	return json.Marshal(formatDurationSecondsCompact(int(d)))
}

func (d *DocumentDuration) seconds() *int {
	if d == nil {
		return nil
	}

	return intPtr(int(*d))
}

// DocumentDurationOf is a number of seconds as a document writes it, nil for
// none.
func DocumentDurationOf(seconds *int) *DocumentDuration {
	if seconds == nil {
		return nil
	}

	value := DocumentDuration(*seconds)

	return &value
}

// byDeadline reports whether the document entry is evaluated by deadline.
func (c *ExportCheck) byDeadline() bool {
	return c.Schedule != nil || c.Grace != nil
}

// heartbeatRequest is the entry as a request. Absent is "none".
func (c *ExportCheck) heartbeatRequest() *heartbeatRequest {
	return createHeartbeatRequest(c.Schedule, c.Grace.seconds(), c.MaxRun.seconds(), &c.Period,
		c.ConfirmationPeriodSeconds, c.RecoveryPeriodSeconds)
}

// projectHeartbeatToExport writes the settings of a check, never its state. The
// period of a cron is computed, so the document leaves it out.
func projectHeartbeatToExport(check *models.Check, exported *ExportCheck) {
	exported.Schedule = scheduleOf(&check.HeartbeatSettings)
	exported.Grace = DocumentDurationOf(check.GraceSeconds)
	exported.MaxRun = DocumentDurationOf(check.MaxRunSeconds)

	if exported.Schedule != nil {
		exported.Period = ""
	}
}

// importHeartbeat forwards the fields of a document entry: absent is an
// explicit "none", so an import takes a check back to its period. An entry with
// neither a schedule nor a period has no opinion on either.
func importHeartbeat(req *UpsertCheckRequest, entry *ExportCheck) {
	if checkerdef.CheckType(entry.Type) != checkerdef.CheckTypeHeartbeat &&
		entry.Schedule == nil && entry.Grace == nil && entry.MaxRun == nil {
		return
	}

	req.Schedule = OptionalSchedule{Set: entry.Schedule != nil || entry.Period != "", Value: entry.Schedule}
	req.GraceSeconds = optionalIntOf(entry.Grace.seconds())
	req.MaxRunSeconds = optionalIntOf(entry.MaxRun.seconds())
}

// heartbeatModal collects the values behind the document defaults that a
// heartbeat evaluated by deadline does not take.
type heartbeatModal struct {
	periods, confirmations, recoveries []int
}

func (m *heartbeatModal) add(check *ExportCheck, period, confirmation, recovery int) {
	if check.Schedule == nil {
		m.periods = append(m.periods, period)
	}

	if !check.byDeadline() {
		m.confirmations = append(m.confirmations, confirmation)
		m.recoveries = append(m.recoveries, recovery)
	}
}

// heartbeatDefaults is the document defaults as they apply to one entry.
func heartbeatDefaults(wire *exportCheckV2, defaults *exportDefaultsV2) *exportDefaultsV2 {
	out := *defaults

	if wire.Schedule != nil {
		out.Period = ""
	}

	if wire.Schedule != nil || wire.Grace != nil {
		out.ConfirmationPeriod, out.RecoveryPeriod = "0s", "0s"
	}

	return &out
}

// documentHeartbeatIssues holds an entry to the rules of the write path.
func documentHeartbeatIssues(check *ExportCheck, where string) []DocumentIssue {
	findings := appendHeartbeatFinding(nil, &requestFieldValues{Type: check.Type, Heartbeat: check.heartbeatRequest()})
	issues := make([]DocumentIssue, 0, len(findings))

	for i := range findings {
		field := findings[i].Name

		switch field {
		case fieldGraceSeconds:
			field = fieldGrace
		case fieldMaxRunSeconds:
			field = fieldMaxRun
		}

		issues = append(issues, DocumentIssue{
			Where: where, Field: field, Code: findings[i].Code, Message: field + " " + findings[i].Message,
		})
	}

	return issues
}

// diffHeartbeat compares when a heartbeat is expected. Absent from the document
// is "none", and the import sends it.
func diffHeartbeat(current, desired *ExportCheck, add func(field, from, to string)) {
	if desired.Schedule != nil || desired.Period != "" {
		add(fieldSchedule, documentScheduleText(current.Schedule), documentScheduleText(desired.Schedule))
	}

	add(fieldGrace, textOfDuration(current.Grace), textOfDuration(desired.Grace))
	add(fieldMaxRun, textOfDuration(current.MaxRun), textOfDuration(desired.MaxRun))
}

func textOfDuration(value *DocumentDuration) string {
	if value == nil {
		return ""
	}

	return formatDurationSecondsCompact(int(*value))
}

func documentScheduleText(schedule *CheckSchedule) string {
	if schedule == nil {
		return ""
	}

	timezone := schedule.Timezone
	if timezone == "" {
		timezone = defaultScheduleTimezone
	}

	return scheduleText(&checkversion.Schedule{Cron: schedule.Cron, Timezone: timezone})
}

// scheduleText is a schedule in a diff: "15 3 * * 1-5 (Europe/Paris)".
func scheduleText(schedule *checkversion.Schedule) string {
	if schedule == nil {
		return ""
	}

	return schedule.Cron + " (" + schedule.Timezone + ")"
}

// patchHeartbeat writes what differs between two snapshots on a PATCH: a
// schedule or a period, never both.
func patchHeartbeat(req *UpdateCheckRequest, current, target *checkversion.Snapshot) {
	sameSchedule := scheduleText(current.Schedule) == scheduleText(target.Schedule)

	if !sameSchedule {
		req.Schedule = OptionalSchedule{Set: true}
		if target.Schedule != nil {
			req.Schedule.Value = &CheckSchedule{Cron: target.Schedule.Cron, Timezone: target.Schedule.Timezone}
		}
	}

	if target.Schedule == nil && target.Period != "" && (!sameSchedule || current.Period != target.Period) {
		req.Period = &target.Period
	}

	if !intPtrEqual(current.GraceSeconds, target.GraceSeconds) {
		req.GraceSeconds = optionalIntOf(target.GraceSeconds)
	}

	if !intPtrEqual(current.MaxRunSeconds, target.MaxRunSeconds) {
		req.MaxRunSeconds = optionalIntOf(target.MaxRunSeconds)
	}
}
