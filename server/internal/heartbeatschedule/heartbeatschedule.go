// Package heartbeatschedule holds the rules of a heartbeat evaluated by
// deadline (spec 2027-01-01-07): which occurrence a signal answers, when the
// next one is missed, and how long a run may last.
//
// It is pure. Every function takes the live state of the check and returns the
// next one; the callers hold the row of the check while they decide and write
// (db.WithHeartbeatLock).
package heartbeatschedule

import (
	"errors"
	"fmt"
	"time"

	"github.com/fclairamb/solidping/server/internal/cronexpr"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

const (
	// maxEarly and earlyShare bound how early a signal may be and still count
	// for the coming occurrence: 5 minutes, and a tenth of the gap before it.
	maxEarly   = 5 * time.Minute
	earlyShare = 10

	// firstOccurrenceDelay leaves time to set up the job of a new check.
	firstOccurrenceDelay = time.Hour

	// periodsPerRun is how long a run may last without a limit of its own.
	// firstSignalPeriods is how long the first signal of a check is awaited.
	periodsPerRun      = 2
	firstSignalPeriods = 2
)

var (
	// ErrUnknownTimezone refuses a timezone that is not an IANA name.
	ErrUnknownTimezone = errors.New("unknown timezone")
	// errNoOccurrence is a cron whose next occurrence cannot be found.
	errNoOccurrence = errors.New("the cron expression has no next occurrence")
)

// LoadTimezone resolves an IANA name. "Local" is refused: it is the timezone of
// the server, which nobody means.
func LoadTimezone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("%w %q", ErrUnknownTimezone, name)
	}

	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("%w %q", ErrUnknownTimezone, name)
	}

	return loc, nil
}

// Schedule is the parsed schedule of one check.
type Schedule struct {
	cron      *cronexpr.Schedule
	loc       *time.Location
	period    time.Duration
	grace     time.Duration
	maxRun    time.Duration
	createdAt time.Time
}

// For parses the schedule of a check.
func For(check *models.Check) (*Schedule, error) {
	sched := &Schedule{
		loc: time.UTC, period: time.Duration(check.Period), createdAt: check.CreatedAt,
		grace: seconds(check.GraceSeconds), maxRun: seconds(check.MaxRunSeconds),
	}

	// A period is never 0 on a stored check; the loop over periods needs it.
	sched.period = max(sched.period, time.Second)

	if check.CronExpression == nil || check.CronTimezone == nil {
		return sched, nil
	}

	cron, err := cronexpr.Parse(*check.CronExpression)
	if err != nil {
		return nil, fmt.Errorf("parse the stored cron: %w", err)
	}

	loc, err := LoadTimezone(*check.CronTimezone)
	if err != nil {
		return nil, err
	}

	sched.cron, sched.loc = cron, loc

	return sched, nil
}

func seconds(value *int) time.Duration {
	if value == nil {
		return 0
	}

	return time.Duration(*value) * time.Second
}

func statusOf(state *models.HeartbeatState) models.ResultStatus {
	if state.LastBeatStatus == nil {
		return models.ResultStatusCreated
	}

	return models.ResultStatus(*state.LastBeatStatus)
}

func isRunning(state *models.HeartbeatState) bool {
	return state.LastBeatAt != nil && statusOf(state) == models.ResultStatusRunning
}

// First is the occurrence awaited by a check that starts being watched now: a
// new check, one whose schedule changed, one that is enabled again. Nil without
// a cron.
func (s *Schedule) First(state *models.HeartbeatState, now time.Time) *time.Time {
	if s.cron == nil {
		return nil
	}

	from := now

	if earliest := s.createdAt.Add(firstOccurrenceDelay); state.LastBeatAt == nil && earliest.After(now) {
		// Next is strictly after its argument, and that very instant will do.
		from = earliest.Add(-time.Nanosecond)
	}

	return s.next(from)
}

func (s *Schedule) next(after time.Time) *time.Time {
	next := s.cron.Next(after, s.loc)
	if next.IsZero() {
		return nil
	}

	return &next
}

// earlyWindow is how long before an occurrence a signal counts for it.
func (s *Schedule) earlyWindow(occurrence time.Time) time.Duration {
	return min(maxEarly, occurrence.Sub(s.cron.Prev(occurrence, s.loc))/earlyShare)
}

// Signal is the state after an inbound signal, and the occurrence it answers
// when there is one. status is its status before inversion.
func (s *Schedule) Signal(
	state models.HeartbeatState, signalAt time.Time, status models.ResultStatus,
) (models.HeartbeatState, *time.Time) {
	if state.BeatIsOld(signalAt) {
		return state, nil
	}

	var answered *time.Time

	if s.cron != nil {
		if state.ExpectedAt == nil {
			state.ExpectedAt = s.First(&state, signalAt)
		}

		if state.ExpectedAt != nil {
			state.ExpectedAt, answered = s.answer(&state, signalAt, status)
		}
	}

	raw := int(status)
	state.LastBeatAt, state.LastBeatStatus = &signalAt, &raw

	return state, answered
}

// answer returns the occurrence awaited after a signal, and the one the signal
// answers.
func (s *Schedule) answer(
	state *models.HeartbeatState, signalAt time.Time, status models.ResultStatus,
) (*time.Time, *time.Time) {
	expected := *state.ExpectedAt

	// The end of a run: its start already chose the occurrence, and those that
	// fell during the run are covered by it.
	if isRunning(state) && status != models.ResultStatusRunning {
		if !expected.After(signalAt) {
			return s.next(signalAt), s.answeredBy(*state.LastBeatAt, expected)
		}

		return &expected, s.answeredBy(*state.LastBeatAt, expected)
	}

	if signalAt.Before(expected.Add(-s.earlyWindow(expected))) {
		return &expected, nil
	}

	// Several occurrences passed while the server was stopped: the signal is
	// the one of the last.
	if last := s.cron.Prev(signalAt.Add(time.Nanosecond), s.loc); last.After(expected) &&
		signalAt.After(expected.Add(s.grace)) {
		expected = last
	}

	return s.next(expected), &expected
}

// answeredBy is the occurrence a run answers, from its start and from the
// occurrence awaited since. Nil when it started at no occurrence.
func (s *Schedule) answeredBy(startedAt, expected time.Time) *time.Time {
	previous := s.cron.Prev(expected, s.loc)
	if previous.IsZero() || startedAt.After(previous.Add(s.grace)) ||
		startedAt.Before(previous.Add(-s.earlyWindow(previous))) {
		return nil
	}

	return &previous
}

// RunDeadline is when the run in progress has lasted too long. Zero when there
// is none.
func (s *Schedule) RunDeadline(state *models.HeartbeatState) time.Time {
	switch {
	case !isRunning(state):
		return time.Time{}
	case s.maxRun > 0:
		return state.LastBeatAt.Add(s.maxRun)
	case s.cron != nil && state.ExpectedAt != nil:
		return state.ExpectedAt.Add(s.grace)
	default:
		return state.LastBeatAt.Add(periodsPerRun * s.period)
	}
}

// Overdue is what an evaluation found at a deadline.
type Overdue struct {
	// Status is down for a signal that never came, timeout for a run that
	// lasted too long.
	Status models.ResultStatus
	// ExpectedAt is the occurrence that was missed. Nil for a run.
	ExpectedAt *time.Time
	DeadlineAt time.Time
	// RunStartedAt is set for a run.
	RunStartedAt *time.Time
	// NextAt is the next time a signal is expected.
	NextAt *time.Time
}

// Evaluation is the outcome of an evaluation: the next state, when to evaluate
// again, and what is overdue, nil when nothing is.
type Evaluation struct {
	State   models.HeartbeatState
	DueAt   time.Time
	Overdue *Overdue
}

// Evaluate reads the state of the check at an instant. lastResultAt is the time
// of its newest result: a deadline without a cron leaves no other trace.
func (s *Schedule) Evaluate(
	state models.HeartbeatState, lastResultAt *time.Time, now time.Time,
) (*Evaluation, error) {
	if s.cron != nil && state.ExpectedAt == nil {
		if state.ExpectedAt = s.First(&state, now); state.ExpectedAt == nil {
			return nil, errNoOccurrence
		}
	}

	if isRunning(&state) {
		return s.evaluateRun(state, now), nil
	}

	if s.cron == nil {
		return s.evaluatePeriod(state, lastResultAt, now), nil
	}

	return s.evaluateCron(state, now)
}

func (s *Schedule) evaluateRun(state models.HeartbeatState, now time.Time) *Evaluation {
	deadline := s.RunDeadline(&state)
	if now.Before(deadline) {
		return &Evaluation{State: state, DueAt: deadline}
	}

	overdue := &Overdue{
		Status: models.ResultStatusTimeout, DeadlineAt: deadline, RunStartedAt: state.LastBeatAt,
	}

	timeout := int(models.ResultStatusTimeout)
	state.LastBeatStatus = &timeout

	if s.cron != nil && !state.ExpectedAt.After(deadline) {
		state.ExpectedAt = s.next(deadline)
	}

	overdue.NextAt = s.Expected(&state, now)

	return &Evaluation{State: state, DueAt: s.Deadline(&state, now), Overdue: overdue}
}

func (s *Schedule) evaluateCron(state models.HeartbeatState, now time.Time) (*Evaluation, error) {
	expected := *state.ExpectedAt
	if deadline := expected.Add(s.grace); now.Before(deadline) {
		return &Evaluation{State: state, DueAt: deadline}, nil
	}

	// One missed occurrence, however many passed while the server was stopped:
	// the last one whose deadline passed. The next one awaited is then in the
	// future, since a signal sent meanwhile was lost.
	missed := expected
	after := expected

	if last := s.cron.Prev(now.Add(-s.grace+time.Nanosecond), s.loc); last.After(expected) {
		missed, after = last, now
	}

	state.ExpectedAt = s.next(after)
	if state.ExpectedAt == nil {
		return nil, errNoOccurrence
	}

	return &Evaluation{
		State: state,
		DueAt: state.ExpectedAt.Add(s.grace),
		Overdue: &Overdue{
			Status: models.ResultStatusDown, ExpectedAt: &missed,
			DeadlineAt: missed.Add(s.grace), NextAt: state.ExpectedAt,
		},
	}, nil
}

func (s *Schedule) evaluatePeriod(state models.HeartbeatState, lastResultAt *time.Time, now time.Time) *Evaluation {
	upcoming := s.upcoming(&state, now)
	evaluation := &Evaluation{State: state, DueAt: upcoming.Add(s.grace)}

	missed := upcoming.Add(-s.period)
	deadline := missed.Add(s.grace)

	// The first signal is not late yet, or the deadline was already answered:
	// by a missed row, or by the signal that came after it.
	if missed.Before(s.firstExpected(&state)) || (lastResultAt != nil && !lastResultAt.Before(deadline)) {
		return evaluation
	}

	evaluation.Overdue = &Overdue{
		Status: models.ResultStatusDown, ExpectedAt: &missed, DeadlineAt: deadline, NextAt: &upcoming,
	}

	return evaluation
}

// firstExpected is when the next signal is expected without a cron.
func (s *Schedule) firstExpected(state *models.HeartbeatState) time.Time {
	if state.LastBeatAt == nil {
		return s.createdAt.Add(firstSignalPeriods * s.period)
	}

	return state.LastBeatAt.Add(s.period)
}

// upcoming is the first time without a cron, from firstExpected and then once
// per period, whose deadline is still to come.
func (s *Schedule) upcoming(state *models.HeartbeatState, now time.Time) time.Time {
	first := s.firstExpected(state)
	if late := now.Sub(first.Add(s.grace)); late >= 0 {
		periods := int64(late/s.period) + 1

		return first.Add(time.Duration(periods * int64(s.period)))
	}

	return first
}

// Expected is when the next signal is expected, nil when nothing says it.
func (s *Schedule) Expected(state *models.HeartbeatState, now time.Time) *time.Time {
	if s.cron == nil {
		upcoming := s.upcoming(state, now)

		return &upcoming
	}

	if state.ExpectedAt == nil {
		return s.First(state, now)
	}

	return state.ExpectedAt
}

// Deadline is when the check is evaluated next: the end of the run in
// progress, or of the grace of the signal expected. Zero when nothing is
// expected.
func (s *Schedule) Deadline(state *models.HeartbeatState, now time.Time) time.Time {
	if isRunning(state) {
		return s.RunDeadline(state)
	}

	expected := s.Expected(state, now)
	if expected == nil {
		return time.Time{}
	}

	return expected.Add(s.grace)
}

// RunStartedAt is the start of the run in progress, nil when there is none.
func RunStartedAt(state *models.HeartbeatState) *time.Time {
	if !isRunning(state) {
		return nil
	}

	return state.LastBeatAt
}
