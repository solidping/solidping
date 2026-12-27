package checks

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A needs-review template update keeps what the check watches, not the
// template's example URL.
func TestReputationTemplateTargetFields(t *testing.T) {
	t.Parallel()

	require.Contains(t, templateTargetFieldsFor("reputation"), "url")
	require.Contains(t, templateTargetFieldsFor("reputation"), "provider")
}
