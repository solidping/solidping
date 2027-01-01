package heartbeatschedule

import (
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Retraction is what a signal changes when it was received before the deadline
// of a missed row that an evaluation had already written.
type Retraction struct {
	// State is the one the check would have had, had the signal been recorded
	// first. Nil when something moved the check since the evaluation: its state
	// is then left alone.
	State *models.HeartbeatState
	// Answered is the occurrence the signal answers.
	Answered *time.Time
}

// Retract tells whether a missed row is wrong given a signal recorded after it,
// nil when it is right. A signal is timed when it arrives and recorded once its
// result script ran, so an evaluation at the deadline can come in between.
//
// It replays both in the order they happened: from the state the evaluation
// read, the signal first, then the evaluation. The row is wrong when that
// evaluation finds nothing overdue.
func (s *Schedule) Retract(
	live models.HeartbeatState, missed *models.Result, signalAt time.Time, status models.ResultStatus,
) *Retraction {
	before, ok := s.stateBefore(&live, missed.Output)
	if !ok {
		return nil
	}

	written, err := s.Evaluate(before, nil, missed.PeriodStart)
	if err != nil || written.Overdue == nil || !signalAt.Before(written.Overdue.DeadlineAt) ||
		s.format(written.Overdue.DeadlineAt) != missed.Output[KeyDeadlineAt] {
		return nil
	}

	after, answered := s.Signal(before, signalAt, status)
	if replayed, err := s.Evaluate(after, nil, missed.PeriodStart); err != nil || replayed.Overdue != nil {
		return nil
	}

	retraction := &Retraction{Answered: answered}

	if sameInstant(live.LastBeatAt, before.LastBeatAt) && sameInstant(live.ExpectedAt, written.State.ExpectedAt) {
		retraction.State = &after
	}

	return retraction
}

// stateBefore is the state an evaluation read, from the row it wrote and the
// state of the check since.
func (s *Schedule) stateBefore(live *models.HeartbeatState, output models.JSONMap) (models.HeartbeatState, bool) {
	var before models.HeartbeatState

	if lastSignalAt := parseTime(output, KeyLastSignalAt); lastSignalAt != nil {
		status := int(models.ResultStatusUp)
		if output[KeyRunStarted] != nil {
			status = int(models.ResultStatusRunning)
		}

		before.LastBeatAt, before.LastBeatStatus = lastSignalAt, &status

		// The row has it to the second, the check exactly.
		if live.LastBeatAt != nil && s.format(*live.LastBeatAt) == s.format(*lastSignalAt) {
			before.LastBeatAt = live.LastBeatAt
		}
	}

	if s.cron == nil {
		return before, true
	}

	if !isRunning(&before) {
		before.ExpectedAt = parseTime(output, KeyExpectedAt)

		return before, before.ExpectedAt != nil
	}

	before.ExpectedAt = live.ExpectedAt

	// The evaluation skipped the occurrences covered by the run. The one
	// awaited during it was the first after its start, or after the one that
	// start answered early.
	deadline := parseTime(output, KeyDeadlineAt)
	if deadline == nil || !sameInstant(live.ExpectedAt, s.next(*deadline)) {
		return before, deadline != nil
	}

	before.ExpectedAt = s.next(*before.LastBeatAt)
	if before.ExpectedAt != nil && !before.LastBeatAt.Before(before.ExpectedAt.Add(-s.earlyWindow(*before.ExpectedAt))) {
		before.ExpectedAt = s.next(*before.ExpectedAt)
	}

	return before, before.ExpectedAt != nil
}

// SignalSince reports whether a signal was recorded after the evaluation that
// wrote a missed row. signal is the newest one of the check and lastBeatAt the
// time the check carries.
func SignalSince(missed, signal *models.Result, lastBeatAt *time.Time) bool {
	if signal == nil {
		return false
	}

	if linked, ok := missed.Output[KeyLastSignalResultUID].(string); ok {
		return signal.UID != linked
	}

	// The evaluation had no raw row to point at: its time tells.
	known := parseTime(missed.Output, KeyLastSignalAt)

	return lastBeatAt != nil && (known == nil || lastBeatAt.Unix() != known.Unix())
}

// KnownSignal is the last signal an evaluation knew of when it wrote a missed
// row: its time, to the second, and its uid. Both are empty without one.
func KnownSignal(missed *models.Result) (time.Time, string) {
	uid, _ := missed.Output[KeyLastSignalResultUID].(string)

	if at := parseTime(missed.Output, KeyLastSignalAt); at != nil {
		return *at, uid
	}

	return time.Time{}, uid
}

func parseTime(output models.JSONMap, key string) *time.Time {
	raw, ok := output[key].(string)
	if !ok {
		return nil
	}

	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil
	}

	return &value
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}

	return a.Equal(*b)
}
