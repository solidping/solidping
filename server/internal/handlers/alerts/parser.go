package alerts

import (
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
)

// The payload is the webhook of Alertmanager (Grafana sends the same fields,
// and the other tools get a template to paste). Every field is optional, and
// one of an unexpected type reads as absent: an odd field never refuses an
// alert.

const (
	maxTitleRunes       = incidents.MaxDeclaredTitleLength
	maxDescriptionRunes = incidents.MaxDeclaredDescriptionLength
	// maxListedAlerts, maxLabels and maxValueRunes bound the list of alerts kept
	// on the incident: a message can hold 1 MiB of labels.
	maxListedAlerts = 50
	maxLabels       = 50
	maxValueRunes   = 1000
	// maxLinkBytes drops an endless link, which would not open once cut.
	maxLinkBytes = 4096

	fieldStatus = "status"
)

// errNotAnObject is returned for a body that is not one JSON object.
var errNotAnObject = errors.New("the body must be a JSON object")

// parseAlert reads one message of the source named sourceName.
func parseAlert(body []byte, sourceName string) (*incidents.SourceAlert, error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil || raw == nil {
		return nil, errNotAnObject
	}

	annotations := object(raw, "commonAnnotations")
	title := oneLine(firstText(
		text(raw, "title"),
		text(annotations, "summary"),
		text(object(raw, "commonLabels"), "alertname"),
		"Alert from "+sourceName,
	))

	alert := &incidents.SourceAlert{
		Key:         firstText(text(raw, "groupKey"), title),
		Ended:       isEnd(text(raw, fieldStatus)),
		Title:       cut(title, maxTitleRunes),
		Description: cut(firstText(text(raw, "message"), text(annotations, "description")), maxDescriptionRunes),
		ExternalURL: link(text(raw, "externalURL")),
	}

	list, _ := raw["alerts"].([]any)
	alert.AlertCount = len(list)

	for _, item := range list[:min(len(list), maxListedAlerts)] {
		if entry, ok := item.(map[string]any); ok {
			alert.Alerts = append(alert.Alerts, listedAlert(entry))
		}
	}

	return alert, nil
}

// isEnd reports whether a status closes the alert. Anything unknown is firing:
// one incident too many is better than a missed alert.
func isEnd(status string) bool {
	switch strings.ToLower(status) {
	case "resolved", "ok", "recovered":
		return true
	default:
		return false
	}
}

// listedAlert keeps what the incident shows of one alert of the group.
func listedAlert(raw map[string]any) models.JSONMap {
	out := models.JSONMap{}

	set := func(key, value string) {
		if value != "" {
			out[key] = cut(value, maxValueRunes)
		}
	}

	set(fieldStatus, text(raw, fieldStatus))
	set("summary", text(object(raw, "annotations"), "summary"))

	if startsAt, err := time.Parse(time.RFC3339, text(raw, "startsAt")); err == nil {
		out["startsAt"] = startsAt.UTC().Format(time.RFC3339)
	}

	if generator := link(text(raw, "generatorURL")); utf8.RuneCountInString(generator) <= maxValueRunes {
		set("generatorUrl", generator)
	}

	if labels := listedLabels(object(raw, "labels")); len(labels) > 0 {
		out["labels"] = labels
	}

	return out
}

func listedLabels(raw map[string]any) map[string]any {
	out := make(map[string]any, min(len(raw), maxLabels))

	for _, name := range slices.Sorted(maps.Keys(raw)) {
		if value := text(raw, name); value != "" && len(out) < maxLabels {
			out[cut(strings.ReplaceAll(name, "\x00", ""), maxValueRunes)] = cut(value, maxValueRunes)
		}
	}

	return out
}

func object(raw map[string]any, key string) map[string]any {
	value, _ := raw[key].(map[string]any)

	return value
}

// text is a string field without its outer spaces, "" for any other type.
// PostgreSQL stores no NUL, in a text or in a JSON column.
func text(raw map[string]any, key string) string {
	value, _ := raw[key].(string)

	return strings.TrimSpace(strings.ReplaceAll(value, "\x00", ""))
}

func firstText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}

	return ""
}

func oneLine(value string) string { return strings.Join(strings.Fields(value), " ") }

func cut(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}

	return strings.TrimSpace(string([]rune(value)[:limit-1])) + "…"
}

// link keeps an absolute http(s) address, and nothing else: the dashboard makes
// it clickable.
func link(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || len(raw) > maxLinkBytes ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}

	return raw
}
