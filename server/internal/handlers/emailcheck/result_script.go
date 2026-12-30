package emailcheck

import (
	"context"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/jmap"
	"github.com/fclairamb/solidping/server/internal/resultscript"
)

// applyResultScript runs the check's result script on a received email (spec
// 2026-12-29-01). `body` is the start of the message, as the mail server
// previews it; the sender, the subject and the authentication are in the
// output. An email that already failed, or that starts a run, is not judged.
//
// An email over the check's limit is recorded as an error, without running the
// script: unlike a beat's, its sender cannot be told to try again.
func (h *Handler) applyResultScript(
	ctx context.Context, check *models.Check, email *jmap.Email, result *models.Result,
) {
	script := checkerdef.ResultScriptFromConfig(check.Config)
	if script == "" || checkerdef.Status(*result.Status) != checkerdef.StatusUp {
		return
	}

	sink := &checkerdef.PayloadSink{}
	sink.Set([]byte(email.Preview))

	judged := &checkerdef.Result{
		Status:   checkerdef.StatusUp,
		Duration: time.Duration(float64(*result.Duration) * float64(time.Millisecond)),
		Metrics:  result.Metrics,
		Output:   result.Output,
	}

	if h.scriptEmails.Allow(check.UID, time.Now()) {
		resultscript.ApplyOrFail(ctx, check.OrganizationUID, script, judged, resultscript.Received{Sink: sink})
	} else {
		resultscript.Fail(judged, resultscript.ErrTooManyEmails)
	}

	resultscript.Store(judged, result)
}
