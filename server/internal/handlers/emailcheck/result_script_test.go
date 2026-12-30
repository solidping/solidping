package emailcheck

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

// The script judges a received email (spec 2026-12-29-01).
func TestEmailResultScript(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		script     string
		recipient  string
		wantStatus checkerdef.Status
		wantRun    bool
	}{
		{
			name: "passes", script: `return typeof body === "string" && result.status === "up";`,
			wantStatus: checkerdef.StatusUp, wantRun: true,
		},
		{name: "fails", script: `return false;`, wantStatus: checkerdef.StatusDown, wantRun: true},
		{
			name: "a failure email is not judged", script: `return true;`, recipient: "+down",
			wantStatus: checkerdef.StatusDown,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			f := newAuthFixture(t, models.JSONMap{checkerdef.ResultScriptConfigKey: tt.script}, &stubResolver{})
			res := f.deliver(t, testToken+tt.recipient+"@inbox.example.com", "<script@x>")

			r.Equal(int(tt.wantStatus), *res.Status, "output: %v", res.Output)

			_, ran := res.Output[checkerdef.OutputKeyResultScript]
			r.Equal(tt.wantRun, ran)
		})
	}
}

// An email over the check's limit is an error that says so, and its script does
// not run. The next one under it is judged again.
func TestEmailResultScriptRateLimit(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	f := newAuthFixture(t, models.JSONMap{
		checkerdef.ResultScriptConfigKey: `return {status: "warning", output: {message: "judged"}};`,
	}, &stubResolver{})
	recipient := testToken + "@inbox.example.com"

	under := f.deliver(t, recipient, "<under@x>")
	r.Equal(int(checkerdef.StatusWarning), *under.Status, "output: %v", under.Output)
	r.Equal("judged", under.Output["message"])

	// Not by sending: under the race detector an email takes longer than the
	// second that gives one back.
	until := time.Now().Add(time.Hour)
	for allowed := true; allowed; {
		allowed = f.h.scriptEmails.Allow(f.check.UID, until)
	}

	over := f.deliver(t, recipient, "<over@x>")
	r.Equal(int(checkerdef.StatusError), *over.Status, "output: %v", over.Output)
	r.Equal("the result script did not run: too many emails for a check with a result script (limit: 1 per second)",
		over.Output["message"])

	// A failure email needs no script, so the limit does not touch it.
	down := f.deliver(t, testToken+"+down@inbox.example.com", "<down@x>")
	r.Equal(int(checkerdef.StatusDown), *down.Status)
}
