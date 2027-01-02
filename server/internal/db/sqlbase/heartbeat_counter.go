package sqlbase

// HeartbeatCounterKey builds the state_entries key holding a check's last
// accepted SP2 replay counter.
//
// Slash-namespaced, per the documented convention for that table's `key`
// column (see the column comment in 001_v0_1_0.up.sql).
func HeartbeatCounterKey(checkUID string) string {
	return "heartbeat_counter/" + checkUID
}
