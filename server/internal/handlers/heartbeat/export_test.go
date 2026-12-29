package heartbeat

import "time"

// UseUpScriptBeats takes every beat a check with a result script may send
// before until.
func (s *Service) UseUpScriptBeats(checkUID string, until time.Time) {
	for s.scriptBeats.Allow(checkUID, until) {
	}
}
