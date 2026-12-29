package emailcheck

import (
	"testing"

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
