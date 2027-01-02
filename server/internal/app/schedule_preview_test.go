package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/cronexpr"
)

// The preview is a read, open to a viewer: an expression over the limit is
// refused on its field before it costs anything (GHSA-2pjg-66vf-mg57).
func TestSchedulePreviewRefusesAnOverlongCron(t *testing.T) {
	t.Parallel()

	env := &teamEnv{viewerEnv: newViewerEnv(t)}
	overlong := strings.Repeat("0", cronexpr.MaxLength) + " 0 * * *"

	for role, token := range map[string]string{"viewer": env.viewerToken, "user": env.userToken} {
		status, out := env.call(http.MethodGet, "/schedule-preview?cron="+url.QueryEscape("@daily"), token, "")
		require.Equal(t, http.StatusOK, status, role)
		require.Len(t, out["occurrences"], 5, role)

		status, out = env.call(http.MethodGet, "/schedule-preview?cron="+url.QueryEscape(overlong), token, "")
		require.Equal(t, http.StatusUnprocessableEntity, status, role)
		require.Equal(t, "VALIDATION_ERROR", out["code"], role)
		require.Equal(t, []any{map[string]any{
			"name":    "schedule.cron",
			"message": "invalid cron expression: the expression has 264 bytes, the limit is 256",
		}}, out["fields"], role)
		t.Logf("%s: %d %v", role, status, out)
	}
}
