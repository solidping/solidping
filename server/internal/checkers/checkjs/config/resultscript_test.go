package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

func TestValidateResultScript(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		checkType string
		value     any
		wantError string
	}{
		{name: "active type", checkType: "http", value: "return true;"},
		{name: "passive type", checkType: "heartbeat", value: "return value.rows > 0;"},
		{name: "absent", checkType: "js"},
		{name: "empty clears it, whatever the type", checkType: "js", value: ""},
		{name: "not a string", checkType: "http", value: 12, wantError: "must be a string"},
		{name: "syntax error", checkType: "http", value: "return (;", wantError: "syntax error"},
		{
			name: "too long", checkType: "http",
			value:     "//" + strings.Repeat("a", checkerdef.MaxResultScriptSize),
			wantError: "at most",
		},
		{name: "a js check", checkType: "js", value: "return true;", wantError: "cannot have"},
		{name: "a plugin", checkType: "x-acme", value: "return true;", wantError: "cannot have"},
		{name: "an unknown type", checkType: "nope", value: "return true;", wantError: "cannot have"},
		{name: "a type that runs in slices", checkType: "crawl", value: "return true;", wantError: "cannot have"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := ValidateResultScript(tt.checkType, map[string]any{checkerdef.ResultScriptConfigKey: tt.value})
			if tt.wantError == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tt.wantError)
		})
	}
}
