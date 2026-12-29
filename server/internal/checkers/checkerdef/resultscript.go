package checkerdef

import (
	"context"
	"sync"
)

// The result script (spec 2026-12-29-01): JavaScript any check may carry in
// the generic `resultScript` config key. It runs on top of the check's result
// and can only keep the verdict or make it worse. Like `ipVersion`, no config
// struct models the key: it is read off the raw config map.

// ResultScriptConfigKey is the config key holding the script.
const ResultScriptConfigKey = "resultScript"

// MaxResultScriptSize caps the script, in bytes.
const MaxResultScriptSize = 16 * 1024

// OutputKeyResultScript is the output key a result script's run is stored
// under. It is present on every result the script judged, which is how the
// server tells a result an older agent submitted without running it.
const OutputKeyResultScript = "resultScript"

// ResultScriptFromConfig returns the result script of a raw config, "" when
// there is none.
func ResultScriptFromConfig(config map[string]any) string {
	script, _ := config[ResultScriptConfigKey].(string)

	return script
}

// SupportsResultScript reports whether checks of a type may carry a result
// script. Not: a js check and a plugin (their own script or program decides),
// a type that runs in slices (it has no single result to judge), and the
// synthetic or system-created types.
func SupportsResultScript(checkType CheckType) bool {
	if checkType == CheckTypeJS || checkType.IsPlugin() {
		return false
	}

	meta := GetCheckTypeMeta(checkType)

	return meta != nil && !meta.MultiStep && !meta.ExcludedFromTally
}

// PayloadSink receives what a check read from its target (an HTTP body, an
// MQTT message) for the result script. The payload is never stored.
type PayloadSink struct {
	mu        sync.Mutex
	payload   []byte
	truncated bool
	set       bool
}

// Set records the payload, cut at MaxPayloadBytes. The last call wins.
func (s *PayloadSink) Set(payload []byte) {
	if s == nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.set = true
	s.truncated = len(payload) > MaxPayloadBytes

	if s.truncated {
		payload = payload[:MaxPayloadBytes]
	}

	s.payload = payload
}

// Payload returns what was recorded, whether it was cut, and whether there is
// anything at all.
func (s *PayloadSink) Payload() ([]byte, bool, bool) {
	if s == nil {
		return nil, false, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.payload, s.truncated, s.set
}

type payloadSinkCtxKey struct{}

// WithPayloadSink asks the checker to hand over what it reads.
func WithPayloadSink(ctx context.Context, sink *PayloadSink) context.Context {
	return context.WithValue(ctx, payloadSinkCtxKey{}, sink)
}

// PayloadSinkFrom returns the sink of ctx, nil when nothing wants the payload.
func PayloadSinkFrom(ctx context.Context) *PayloadSink {
	sink, _ := ctx.Value(payloadSinkCtxKey{}).(*PayloadSink)

	return sink
}
