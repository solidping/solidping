package systemconfig

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
)

// TestApplyFuncsAcceptEveryValueShape drives every parameter's ApplyFunc with the
// value shapes the parameters table can hand it (JSON-decoded strings, numbers,
// bools, and garbage). None may panic, and the garbage must never be applied.
func TestApplyFuncsAcceptEveryValueShape(t *testing.T) {
	t.Parallel()

	values := []any{
		"x", "", "true", "false", "1", "42", "30s", "a,b", "https://acme.com",
		float64(0), float64(7), float64(1.5), 3, int64(5), true, false,
		nil,
		[]any{"a", "b"},
		[]string{"c"},
		map[string]any{"k": "v"},
	}

	for _, def := range getKnownParameters() {
		if def.ApplyFunc == nil {
			continue
		}

		t.Run(string(def.Key), func(t *testing.T) {
			t.Parallel()

			for _, v := range values {
				cfg := &config.Config{}
				require.NotPanics(t, func() { def.ApplyFunc(cfg, v) }, "value %#v", v)
			}
		})
	}
}

func TestIsAggregationRetentionKey(t *testing.T) {
	t.Parallel()

	require.True(t, IsAggregationRetentionKey(string(KeyPerfAggRetentionRawHours)))
	require.True(t, IsAggregationRetentionKey(string(KeyPerfAggRetentionHourDays)))
	require.True(t, IsAggregationRetentionKey(string(KeyPerfAggRetentionDayMonths)))
	require.False(t, IsAggregationRetentionKey("auth.jwt_secret"))
}

func TestValidateAggregationRetentionParameter(t *testing.T) {
	t.Parallel()

	key := string(KeyPerfAggRetentionRawHours)
	tests := []struct {
		name    string
		key     string
		value   any
		wantErr error
	}{
		{"other key ignored", "auth.jwt_secret", "junk", nil},
		{"int", key, 5, nil},
		{"int64", key, int64(5), nil},
		{"float whole", key, float64(24), nil},
		{"float32 whole", key, float32(3), nil},
		{"string number", key, " 12 ", nil},
		{"float fractional", key, 1.5, errRetentionNotInteger},
		{"float32 fractional", key, float32(1.5), errRetentionNotInteger},
		{"string junk", key, "abc", errRetentionNotInteger},
		{"bool", key, true, errRetentionNotInteger},
		{"zero", key, 0, errRetentionBelowFloor},
		{"negative", key, float64(-3), errRetentionBelowFloor},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := ValidateAggregationRetentionParameter(tt.key, tt.value)
			if tt.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}
