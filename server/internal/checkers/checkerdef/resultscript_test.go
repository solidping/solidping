package checkerdef

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSupportsResultScript(t *testing.T) {
	t.Parallel()

	for checkType, want := range map[CheckType]bool{
		CheckTypeHTTP: true, CheckTypeMQTT: true, CheckTypeMQTTListen: true,
		CheckTypeHeartbeat: true, CheckTypeEmail: true,
		CheckTypeJS: false, CheckTypeSleep: false, CheckTypePrivateLocation: false, "x-acme": false, "nope": false,
	} {
		require.Equal(t, want, SupportsResultScript(checkType), checkType)
	}
}

func TestPayloadSink(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	// Nothing asked for the payload: recording it is a no-op.
	none := PayloadSinkFrom(context.Background())
	r.Nil(none)
	none.Set([]byte("x"))

	_, _, ok := none.Payload()
	r.False(ok)

	sink := &PayloadSink{}
	_, _, ok = sink.Payload()
	r.False(ok)

	PayloadSinkFrom(WithPayloadSink(context.Background(), sink)).Set([]byte("hello"))

	payload, truncated, ok := sink.Payload()
	r.True(ok)
	r.False(truncated)
	r.Equal("hello", string(payload))

	sink.Set(make([]byte, MaxPayloadBytes+1))

	payload, truncated, _ = sink.Payload()
	r.True(truncated)
	r.Len(payload, MaxPayloadBytes)
}
