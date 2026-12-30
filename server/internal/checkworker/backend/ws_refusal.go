package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

const (
	// refusalBackoff is the wait after the first refused dial: short, for a
	// refusal that ends quickly.
	refusalBackoff = time.Minute
	// maxRefusalBackoff caps the wait between two refused dials. The agent
	// never gives up: it comes back alone when the refusal ends.
	maxRefusalBackoff = 10 * time.Minute
)

// errReenrollRefused marks a refused identity whose enrollment token was
// refused as well.
var errReenrollRefused = errors.New("enrolling again failed")

// RefusedError is a refusal in progress: the server answered and does not
// accept this agent. Until RetryIn has passed, every path that needs a
// connection gets it at once, without a dial.
type RefusedError struct {
	// Status is the HTTP status of the refused reconnect: 403 for a revoked
	// agent, 401 for one the server does not accept, 429 for one that restarts
	// too often.
	Status int
	// RetryIn is the time left before the next dial.
	RetryIn time.Duration
	// Err is the error of the refused dial.
	Err error
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("the server refuses this agent, next try in %s: %v", e.RetryIn.Round(time.Second), e.Err)
}

func (e *RefusedError) Unwrap() error { return e.Err }

// tooManyBootsError is ErrTooManyBoots with the wait the server asked for.
type tooManyBootsError struct {
	retryAfter time.Duration
}

func (e *tooManyBootsError) Error() string { return ErrTooManyBoots.Error() }

func (e *tooManyBootsError) Is(target error) bool { return target == ErrTooManyBoots }

// retryAfterOf reads a Retry-After in seconds, 0 when there is none. It is
// capped like any other wait between two refused dials.
func retryAfterOf(resp *http.Response) time.Duration {
	seconds, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || seconds < 0 {
		return 0
	}

	return time.Duration(min(seconds, int(maxRefusalBackoff.Seconds()))) * time.Second
}

// refusal is the refusal in progress, the zero value when there is none.
type refusal struct {
	err    error
	status int
	// delay is the current backoff step, before jitter.
	delay time.Duration
	// nextDial is when the next dial is due (monotonic clock).
	nextDial time.Time
}

// refused returns the refusal in progress, nil when there is none.
func (b *WSBackend) refused() *RefusedError {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.refusal.err == nil {
		return nil
	}

	return &RefusedError{
		Status:  b.refusal.status,
		RetryIn: max(b.refusal.nextDial.Sub(b.now().mono), 0),
		Err:     b.refusal.err,
	}
}

// refusedUntilDue is refused while the next dial is not due yet.
func (b *WSBackend) refusedUntilDue() *RefusedError {
	if refused := b.refused(); refused != nil && refused.RetryIn > 0 {
		return refused
	}

	return nil
}

// refusalStatus is the HTTP status of a dial that failed because the server
// refuses this agent, 0 for any other failure. A 401 is only a refusal when no
// enrollment token can replace the identity: none is configured, or the server
// refused it too.
func (b *WSBackend) refusalStatus(err error) int {
	switch {
	case errors.Is(err, ErrAgentRevoked):
		return http.StatusForbidden
	case errors.Is(err, ErrTooManyBoots):
		return http.StatusTooManyRequests
	case errors.Is(err, errReenrollRefused),
		errors.Is(err, ErrAuthRefused) && b.enrollmentToken == "":
		return http.StatusUnauthorized
	default:
		return 0
	}
}

// noteDialFailure records the outcome of a failed dial. A refusal starts or
// goes on, with a longer wait, and comes back as a RefusedError. Any other
// failure ends the refusal in progress and is returned as is: the normal
// backoff applies. (A successful dial ends it in activateConn.)
func (b *WSBackend) noteDialFailure(ctx context.Context, err error) error {
	status := b.refusalStatus(err)

	b.mu.Lock()
	previous := b.refusal

	if status == 0 {
		b.refusal = refusal{}
		b.mu.Unlock()

		return err
	}

	delay := min(max(previous.delay*2, refusalBackoff), maxRefusalBackoff)
	retryIn := jitterDuration(delay)

	var tooMany *tooManyBootsError
	if errors.As(err, &tooMany) {
		retryIn = max(retryIn, tooMany.retryAfter)
	}

	b.refusal = refusal{err: err, status: status, delay: delay, nextDial: b.now().mono.Add(retryIn)}
	agentUID := b.identity.AgentUID
	b.mu.Unlock()

	// Once in plain words, then one line per dial.
	level, msg := slog.LevelWarn, "agent is still refused by the server"
	if status != previous.status {
		level, msg = slog.LevelError, b.refusalMessage(status)
	}

	b.logger.With(b.elapsedAttrs("offline_for", b.disconnectedSince())...).Log(ctx, level, msg,
		"agent_uid", agentUID, "status", status, "retry_in", retryIn.Round(time.Second), "error", err)

	return &RefusedError{Status: status, RetryIn: retryIn, Err: err}
}

// refusalMessage tells the operator what a refusal means and what to do. A 401
// is also a clock skew or a bad signature, so it never says for sure that the
// agent was deleted.
func (b *WSBackend) refusalMessage(status int) string {
	switch {
	case status == http.StatusForbidden:
		return "this agent was revoked: remove its stored identity and enroll it again with a new token, or stop it"
	case status == http.StatusTooManyRequests:
		return "the server holds this agent back: too many of its processes started in a short time; " +
			"find what restarts it, or what else runs with its keys"
	case b.enrollmentToken != "":
		return "the server accepts neither this agent nor its enrollment token: " +
			"the agent was deleted, or its clock is wrong; set a new enrollment token, check the clock, or stop it"
	default:
		return "the server does not accept this agent: it was deleted, or its clock is wrong; " +
			"enroll it with a token, check the clock, or stop it"
	}
}
