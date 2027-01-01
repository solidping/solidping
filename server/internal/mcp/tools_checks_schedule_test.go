package mcp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCheckToolsSchedule proves the timing of a heartbeat (spec 2027-01-01-07)
// reaches the service: set by create_check, changed and removed by update_check.
func TestCheckToolsSchedule(t *testing.T) {
	t.Parallel()
	r := require.New(t)
	h, _, ctx, org, _ := newInvertedToolEnv(t)

	type check struct {
		UID      string `json:"uid"`
		Period   string `json:"period"`
		Schedule *struct {
			Cron     string `json:"cron"`
			Timezone string `json:"timezone"`
		} `json:"schedule"`
		GraceSeconds  *int `json:"graceSeconds"`
		MaxRunSeconds *int `json:"maxRunSeconds"`
	}

	read := func(result ToolCallResult) check {
		r.False(result.IsError, "%v", result.Content)

		var out check
		r.NoError(json.Unmarshal([]byte(result.Content[0].Text), &out))

		return out
	}

	create := map[string]any{
		"name": "Acme backup", "slug": "acme-backup", "type": "heartbeat", "config": map[string]any{},
		schemaKeySchedule:     map[string]any{"cron": "15 3 * * *", "timezone": "Europe/Paris"},
		schemaKeyGraceSeconds: float64(1800), schemaKeyMaxRunSeconds: float64(3600),
	}
	created := read(h.toolCreateCheck(ctx, org, create))
	r.Equal("15 3 * * *", created.Schedule.Cron)
	r.Equal("Europe/Paris", created.Schedule.Timezone)
	r.Equal(1800, *created.GraceSeconds)
	r.Equal(3600, *created.MaxRunSeconds)

	update := func(args map[string]any) ToolCallResult {
		args[propIdentifier] = created.UID

		return h.toolUpdateCheck(ctx, org, args)
	}

	renamed := read(update(map[string]any{schemaKeyName: "Renamed"}))
	r.Equal(created.Schedule, renamed.Schedule)
	r.Equal(1800, *renamed.GraceSeconds)

	plain := read(update(map[string]any{
		schemaKeySchedule: nil, schemaKeyGraceSeconds: nil, schemaKeyMaxRunSeconds: nil, schemaKeyPeriod: "01:00:00",
	}))
	r.Nil(plain.Schedule)
	r.Nil(plain.GraceSeconds)
	r.Nil(plain.MaxRunSeconds)
	r.Equal("01:00:00", plain.Period)

	r.True(update(map[string]any{schemaKeySchedule: "daily"}).IsError)

	create[schemaKeySlug], create[schemaKeySchedule] = "acme-other", "daily"
	r.True(h.toolCreateCheck(ctx, org, create).IsError)
}
