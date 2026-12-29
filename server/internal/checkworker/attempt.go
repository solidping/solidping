package checkworker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkjs"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/integrations/tunnel"
	"github.com/fclairamb/solidping/server/internal/prommetrics"
	"github.com/fclairamb/solidping/server/internal/relay"
)

// checkAttempt is one execution of a check's probe.
type checkAttempt struct {
	job *models.CheckJob
	// storedConfig is the config before its references were resolved.
	storedConfig map[string]any
	checker      checkerdef.Checker
	config       checkerdef.Config
	share        *checkerdef.BrokerShare
	// hardBudget is the check timeout plus the time the checker declared it
	// needs after its verdict.
	hardBudget time.Duration
	// extraBudget is that second part.
	extraBudget   time.Duration
	forcedCapture bool
	// clamped is set when the cost-aware timeout gave this attempt less than
	// the full check timeout. Never set for a timeout the user chose.
	clamped   bool
	startTime time.Time
}

// attemptOutcome is what an attempt ended with: a result, or the error of a
// tunnel that did not open (the probe never ran).
type attemptOutcome struct {
	result        *checkerdef.Result
	tunnelErr     error
	tunnel        *activeTunnel
	egressDenials *egress.Recorder
	// offline is set when the private location the check goes through was not
	// connected, or lost its connection during the run: nothing is known about
	// the target.
	offline bool
	// payload is what the checker read from the target, for the check's
	// result script. Nil without one.
	payload *checkerdef.PayloadSink
}

// timedOut reports whether the attempt ran out of time. An abandoned checker
// does not count: it ignored its deadline and may still be running.
func (o *attemptOutcome) timedOut() bool {
	if o.tunnelErr != nil {
		return errors.Is(o.tunnelErr, context.DeadlineExceeded)
	}

	return o.result.Status == checkerdef.StatusTimeout &&
		o.result.Output[checkerdef.OutputKeyError] != ErrCheckerAbandoned.Error()
}

// shouldRetryWithFullTimeout reports whether the attempt was cut by the
// cost-aware timeout and deserves the full one. That timeout is a guess about
// the usual duration (it protects the runner pool), so a target slower than
// usual must not fail on it alone: only a run given the full check timeout may
// report a timeout.
func (r *CheckWorker) shouldRetryWithFullTimeout(
	ctx context.Context, attempt *checkAttempt, outcome *attemptOutcome,
) bool {
	// Not while shutting down: the shutdown waits for the running checks.
	return attempt.clamped && !outcome.offline && outcome.timedOut() && ctx.Err() == nil && repeatable(attempt)
}

// repeatable reports whether an attempt can run twice for one result.
//   - A script may act on its target, and holds repair grants.
//   - An SMTP check may have sent its message before the timeout.
//   - A burst (icmp) already sends several packets, each with its own timeout.
//   - A broker check has the state of its kept connection in share.
func repeatable(attempt *checkAttempt) bool {
	checkType := checkerdef.CheckType(attempt.job.Type)
	if checkType == checkerdef.CheckTypeJS || checkType == checkerdef.CheckTypeSMTP {
		return false
	}

	_, burst := attempt.config.(checkerdef.BurstBudgeter)

	return !burst && attempt.share == nil
}

// retryWithFullTimeout runs the probe again, at once, with the full check
// timeout, and returns the outcome of that run: it alone is recorded. The
// lease (checkjobsvc.LeaseDuration) covers both runs with the default
// settings: the first is shorter than the full timeout (15s), and the lease
// has a margin of 30s on top of it.
func (r *CheckWorker) retryWithFullTimeout(
	ctx context.Context, logger *slog.Logger, first *checkAttempt, firstOutcome attemptOutcome,
) attemptOutcome {
	fullTimeout := r.schedParams.EffectiveCheckTimeout()

	// A fresh config: the first one carries the shorter timeout.
	config, ok := r.parseConfig(checkerdef.CheckType(first.job.Type))
	if !ok {
		return firstOutcome
	}

	if err := config.FromMap(configWithDefaultTimeout(first.job.Config, fullTimeout)); err != nil {
		return firstOutcome
	}

	r.selectRegion(config, first.job)

	logger.InfoContext(ctx, "Check cut by the cost-aware timeout: running it again with the full timeout",
		"check_uid", first.job.CheckUID,
		"check_type", first.job.Type,
		"first_timeout", (first.hardBudget - first.extraBudget).String(),
		"full_timeout", fullTimeout.String())

	second := *first
	second.config = config
	second.hardBudget = fullTimeout + first.extraBudget
	second.clamped = false

	return r.runAttempt(ctx, logger, &second)
}

// runAttempt executes the probe once, in its own context and tunnel.
//
// The execution *context* deadline is checkTimeout + 1s + extraBudget
// (spec 2026-07-10-11, extraBudget added by spec 2026-09-25-35): the +1s
// margin lets a checker that honors its own timeout report a clean
// StatusTimeout result before the hard context cancellation, instead of
// the generic context-deadline-exceeded; extraBudget is the wall-clock a
// checker declared (via checkerdef.ExtraBudgeter) it needs AFTER that
// verdict — e.g. to photograph a session it is keeping alive past the
// probe. The budget handed down to the checker stays checkTimeout (no
// +1s, no extraBudget), so the checker-level timeout always fires first,
// and the watchdog below is sized off the SAME extended budget so it
// cannot abandon a checker that is legitimately using the extra time.
//
//nolint:funlen // one linear setup of the execution context, then the run
func (r *CheckWorker) runAttempt(ctx context.Context, logger *slog.Logger, attempt *checkAttempt) attemptOutcome {
	job := attempt.job

	execCtx, cancel := context.WithTimeout(context.Background(), attempt.hardBudget+time.Second)
	defer cancel()

	// Detaching from ctx above drops its values; carry the tunnel-resolver
	// override across so a per-execution resolver is still honored.
	execCtx = tunnel.CarryResolver(ctx, execCtx)

	// Egress policy (spec 2026-09-25-19): every outbound connection of this
	// execution — the SSH bastion included — goes through the worker's guard,
	// and any refusal is recorded so the result reports it uniformly.
	execCtx, egressDenials := r.withEgress(execCtx)

	// The check's identity, for checkers that keep state per check across
	// executions (the HTTP keep-alive pool, issue 1291), and for the tunnel
	// through a private location, which names the check it is for.
	execCtx = checkerdef.WithCheckUID(execCtx, job.CheckUID)

	// Tunnel-capable checks (`tunnelCheckUid` in config) dial their probe
	// through an SSH check's connection. A fresh session is established per
	// execution — the dependency is config-level, not runtime-level — and torn
	// down when this job finishes. Establishing it here (rather than inside the
	// checker) is what keeps DB/credential concerns out of the checkers: they
	// only see a dialer on their context.
	activeTun, tunnelErr := r.setupJobTunnel(execCtx, job, attempt.share)
	if tunnelErr != nil {
		return attemptOutcome{
			tunnelErr: tunnelErr, tunnel: activeTun, egressDenials: egressDenials,
			offline: errors.Is(tunnelErr, relay.ErrOffline),
		}
	}

	if activeTun != nil {
		defer closeJobTunnel(activeTun, attempt.share)

		execCtx = checkerdef.WithTunnelDialer(execCtx, activeTun.dialer())
	}

	if attempt.share != nil {
		execCtx = checkerdef.WithBrokerShare(execCtx, attempt.share)
	}

	// Address family pinning (`ipVersion` in config, spec 2026-08-09-02). Read
	// generically off the raw config map like `timeout`/`tunnelCheckUid`, so no
	// checker config struct carries the field, and handed to the checkers on the
	// context — the same seam the tunnel dialer uses.
	//
	// Only an explicitly pinned family touches the context: an unset/auto check
	// keeps IPVersionFrom returning IPVersionAuto and every checker's address
	// pick stays byte-for-byte what it was. A malformed value cannot reach here
	// (write-time validation rejects it), so a parse failure is treated as auto
	// rather than failing a check that used to run.
	if version, versionErr := checkerdef.IPVersionFromConfig(job.Config); versionErr != nil {
		logger.WarnContext(ctx, "Ignoring invalid ipVersion in check config",
			"check_uid", job.CheckUID, "error", versionErr)
	} else if version.Explicit() {
		execCtx = checkerdef.WithIPVersion(execCtx, version)
	}

	execCtx = applySMTPDeliveryContext(execCtx, job)

	if checkerdef.CheckType(job.Type) == checkerdef.CheckTypeJS {
		execCtx = checkjs.WithStoredRepairHold(execCtx, attempt.storedConfig)
		execCtx = checkjs.WithStoredAllowedHosts(execCtx, attempt.storedConfig)
	}

	// "Capture now" (spec 2026-09-25-34): forcedCapture was resolved by
	// executeJob, whose execution-budget sizing also depends on it.
	if attempt.forcedCapture {
		execCtx = checkerdef.WithForcedCapture(execCtx)
	}

	// The values the env/param references resolved to: a redirect to another
	// origin withholds the headers carrying one (spec 2026-11-15-01).
	execCtx = checkerdef.WithResolvedReferenceValues(execCtx, job.ResolvedRefValues)

	// The owning organization, for checkers that resolve an org-scoped
	// reference (a freebox or kubernetes connection): their resolvers refuse
	// a connection of another organization.
	execCtx = checkerdef.WithOrganizationUID(execCtx, job.OrganizationUID)

	// The result script (spec 2026-12-29-01) reads what the checker received.
	var payload *checkerdef.PayloadSink

	if checkerdef.ResultScriptFromConfig(job.Config) != "" {
		payload = &checkerdef.PayloadSink{}
		execCtx = checkerdef.WithPayloadSink(execCtx, payload)
	}

	execStart := time.Now()
	result, err := r.runCheckerGuarded(
		execCtx, logger, attempt.checker, attempt.config, job, attempt.hardBudget, attempt.startTime,
	)
	prommetrics.RecordCheckStage("execute", time.Since(execStart).Seconds())
	if err != nil {
		duration := time.Since(attempt.startTime)

		// Distinguish timeout (check took too long) from other errors
		if errors.Is(err, context.DeadlineExceeded) {
			logger.WarnContext(ctx, "Check execution timed out", "duration_ms", duration.Milliseconds())
			result = &checkerdef.Result{
				Status:   checkerdef.StatusTimeout,
				Duration: duration,
				Output: map[string]any{
					checkerdef.OutputKeyError: "check execution timed out",
				},
			}
		} else {
			logger.ErrorContext(ctx, "Check execution failed", "error", maskErrorText(job, err.Error()))
			result = &checkerdef.Result{
				Status:   checkerdef.StatusError,
				Duration: duration,
				Output: map[string]any{
					checkerdef.OutputKeyError: err.Error(),
				},
			}
		}
	}

	// Tunnel bookkeeping: record setup time as its own metric (never folded into
	// the check's Duration — the checker times only its own probe, so latency
	// graphs stay about the target rather than about SSH handshakes), and
	// re-classify a failure the bastion itself caused.
	activeTun.annotate(result)

	// A refused destination wins over whatever the checker made of it.
	r.applyEgressDenial(ctx, job, result, egressDenials)

	return attemptOutcome{result: result, offline: activeTun.offline(result), payload: payload}
}
