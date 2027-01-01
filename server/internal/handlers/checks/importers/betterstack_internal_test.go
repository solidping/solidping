package importers

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/handlers/checks"
)

func TestConvertBetterStackHeartbeatClampsAGraceOfYears(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	warn := &warnings{}
	check, ok := convertBetterStackHeartbeat(&betterStackItem{
		ID: "1", Attributes: json.RawMessage(`{"name":"Rare job","period":86400,"grace":99999999}`),
	}, newSlugSet(), warn)
	r.True(ok)
	r.EqualValues(checks.MaxHeartbeatSeconds, *check.Grace)
	r.Len(warn.list, 1)
	r.Equal("grace", warn.list[0].Field)
}
