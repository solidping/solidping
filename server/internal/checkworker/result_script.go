package checkworker

import (
	"context"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/resultscript"
)

// signalScriptsBudget bounds the result scripts of all the checks listening
// through one broker check: they run at the end of its run, under its lease.
const signalScriptsBudget = 15 * time.Second

// applyResultScripts runs the check's own result script on its result, then
// those of the checks that listened through this run, each on the last
// message it accepted: at most one run per check and per run of the broker
// check, however many messages arrived.
//
// Not on the runner's context: like the probe, a run started before a shutdown
// completes.
func applyResultScripts(
	job *models.CheckJob, result *checkerdef.Result, payload *checkerdef.PayloadSink, share *checkerdef.BrokerShare,
) {
	resultscript.ApplyOrFail(context.Background(), job.OrganizationUID,
		checkerdef.ResultScriptFromConfig(job.Config), result, resultscript.Received{Sink: payload})

	if share == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), signalScriptsBudget)
	defer cancel()

	applySignalScripts(ctx, job.OrganizationUID, share)
}

// applySignalScripts runs the result scripts of the checks that listened
// through a broker check, until ctx ends.
func applySignalScripts(ctx context.Context, orgUID string, share *checkerdef.BrokerShare) {
	scripts := make(map[string]string)

	for i := range share.Listeners {
		if script := checkerdef.ResultScriptFromConfig(share.Listeners[i].Config); script != "" {
			scripts[share.Listeners[i].CheckUID] = script
		}
	}

	if len(scripts) == 0 {
		return
	}

	signals := share.Signals()

	// No more at once than the organization may run: the others would only fill
	// its queue, and those over it would be refused.
	var group errgroup.Group

	group.SetLimit(resultscript.PerOrganization())

	for i := range signals {
		if script := scripts[signals[i].CheckUID]; script != "" {
			group.Go(func() error {
				applySignalScript(ctx, orgUID, script, &signals[i])

				return nil
			})
		}
	}

	_ = group.Wait() // applySignalScript records its own failures
}

func applySignalScript(ctx context.Context, orgUID, script string, signal *checkerdef.BrokerSignal) {
	sink := &checkerdef.PayloadSink{}
	sink.Set(signal.Payload)

	result := &checkerdef.Result{Status: signal.Status, Output: signal.Output}
	resultscript.ApplyOrFail(ctx, orgUID, script, result, resultscript.Received{Sink: sink})

	signal.Status, signal.Output, signal.Metrics = result.Status, result.Output, result.Metrics
	signal.Payload = nil
}

// withScriptReason adds what the result script of a passive check said about
// its last signal to the message of an evaluation.
func withScriptReason(message string, signal *models.Result) string {
	if _, ran := signal.Output[checkerdef.OutputKeyResultScript]; !ran {
		return message
	}

	if reason, ok := signal.Output[checkerdef.OutputKeyError].(string); ok && reason != "" {
		return message + ": " + reason
	}

	return message
}
