package models

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeSCIMAddress(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]string{
		"alice@acme.com":         "alice@acme.com",
		"  Alice@ACME.com\n":     "alice@acme.com",
		"alice+a+b@acme.com":     "alice@acme.com",
		"al.ice@acme.com":        "al.ice@acme.com",
		"+alice@acme.com":        "+alice@acme.com",
		"alice@acme+eu.com":      "alice@acme+eu.com",
		"":                       "",
		"00u1abcd":               "",
		"ACME\\alice":            "",
		"@acme.com":              "",
		"alice@":                 "",
		"Alice <alice@acme.com>": "",
	} {
		require.Equal(t, want, NormalizeSCIMAddress(raw), raw)
	}
}
