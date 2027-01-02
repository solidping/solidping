package relay

import (
	"bytes"
	"testing"
)

// FuzzWire covers the messages of the relay protocol, which the server reads
// from agents and agents read from the server.
func FuzzWire(f *testing.F) {
	f.Add(encodeOpen(7, &OpenRequest{Host: "192.168.1.20", Port: 5432, window: 4096}))
	f.Add(encodeOpened(7, &OpenResult{Text: "192.168.1.20:5432", window: 4096}))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, msg []byte) {
		head, payload, err := parseHeader(msg)
		if err != nil {
			return
		}

		if open, openErr := decodeOpen(payload); openErr == nil {
			again, againErr := decodeOpen(encodeOpen(head.stream, open)[headerSize:])
			if againErr != nil || *again != *open {
				t.Fatalf("open %+v came back as %+v (%v)", open, again, againErr)
			}
		}

		if opened, openedErr := decodeOpened(payload); openedErr == nil {
			encoded := encodeOpened(head.stream, opened)

			again, againErr := decodeOpened(encoded[headerSize:])
			if againErr != nil || *again != *opened {
				t.Fatalf("opened %+v came back as %+v (%v)", opened, again, againErr)
			}

			if !bytes.Equal(encoded, encodeOpened(head.stream, again)) {
				t.Fatalf("opened %+v is not stable", opened)
			}
		}
	})
}
