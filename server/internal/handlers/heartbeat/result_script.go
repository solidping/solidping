package heartbeat

import (
	"context"
	"errors"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/resultscript"
)

// outputKeyData holds the caller's own data in a beat's output.
const outputKeyData = "data"

// ErrOverloaded is returned for a beat its check's result script could not
// judge now. Nothing is recorded, and the sender may try again.
var ErrOverloaded = errors.New("heartbeat not recorded")

// applyResultScript runs the check's result script on a beat (spec
// 2026-12-29-01), whatever transport carried it. `value` is the data sent with
// the beat. A beat that reports a failure, or a run that starts, is not judged.
//
// A beat that cannot be judged is refused rather than recorded as good.
func (s *Service) applyResultScript(ctx context.Context, check *models.Check, result *models.Result) error {
	script := checkerdef.ResultScriptFromConfig(check.Config)
	if script == "" || result.Status == nil || checkerdef.Status(*result.Status) != checkerdef.StatusUp {
		return nil
	}

	if !s.scriptBeats.Allow(check.UID, time.Now()) {
		return errors.Join(ErrOverloaded, resultscript.ErrTooManyBeats)
	}

	judged := &checkerdef.Result{
		Status:   checkerdef.StatusUp,
		Duration: time.Duration(float64(*result.Duration) * float64(time.Millisecond)),
		Metrics:  result.Metrics,
		Output:   result.Output,
	}

	if err := resultscript.Apply(
		ctx, check.OrganizationUID, script, judged, resultscript.Received{Value: result.Output[outputKeyData]},
	); err != nil {
		return errors.Join(ErrOverloaded, err)
	}

	resultscript.Store(judged, result)

	return nil
}
