package jmap

import (
	"bytes"
	"testing"
)

// FuzzParseSSE covers the event stream of a JMAP server.
func FuzzParseSSE(f *testing.F) {
	f.Add([]byte("event: state\ndata: {\"changed\":{}}\n\n: ping\n\n"))
	f.Add([]byte("data: one\ndata: two\n\n"))

	f.Fuzz(func(t *testing.T, stream []byte) {
		err := parseSSE(bytes.NewReader(stream), func(event EventSourceEvent) error {
			if event.Type == "" {
				t.Fatal("event without a type")
			}

			return nil
		})
		if err == nil {
			t.Fatal("the end of the stream is an error")
		}
	})
}
