package heartbeatschedule

import (
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Keys of the output of a row written at a deadline. The alert texts read them
// back from the incident.
const (
	KeyMessage             = "message"
	KeyEvaluation          = "evaluation"
	KeyExpectedAt          = "expectedAt"
	KeyDeadlineAt          = "deadlineAt"
	KeyNextExpectedAt      = "nextExpectedAt"
	KeyTimezone            = "timezone"
	KeyRunStarted          = "runStarted"
	KeyLastSignalAt        = "lastSignalAt"
	KeyLastSignalResultUID = "lastSignalResultUid"
)

const (
	messageMissed  = "Heartbeat missed"
	messageTooLong = "Run started but never completed"
)

// Output is the output of the row of an overdue signal. state is the one the
// evaluation read, whose last signal it reports.
func (s *Schedule) Output(overdue *Overdue, state *models.HeartbeatState) map[string]any {
	output := map[string]any{
		KeyMessage:    messageMissed,
		KeyEvaluation: true,
		KeyDeadlineAt: s.format(overdue.DeadlineAt),
		KeyTimezone:   s.loc.String(),
	}

	if overdue.RunStartedAt != nil {
		output[KeyMessage] = messageTooLong
	}

	for key, value := range map[string]*time.Time{
		KeyExpectedAt:     overdue.ExpectedAt,
		KeyNextExpectedAt: overdue.NextAt,
		KeyRunStarted:     overdue.RunStartedAt,
	} {
		if value != nil {
			output[key] = s.format(*value)
		}
	}

	// Exact, unlike the others: it tells this signal from another one of the
	// same second.
	if state.LastBeatAt != nil {
		output[KeyLastSignalAt] = state.LastBeatAt.In(s.loc).Format(time.RFC3339Nano)
	}

	return output
}

func (s *Schedule) format(value time.Time) string {
	return value.In(s.loc).Format(time.RFC3339)
}
