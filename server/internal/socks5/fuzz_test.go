package socks5

import (
	"bytes"
	"io"
	"testing"
)

type scriptedServer struct {
	io.Reader
	io.Writer
}

// FuzzClient covers the replies of a SOCKS5 proxy.
func FuzzClient(f *testing.F) {
	f.Add([]byte{5, 0, 5, 0, 0, 1, 10, 0, 0, 1, 0, 80})
	f.Add([]byte{5, 2, 1, 0, 5, 0, 0, 3, 4, 'a', 'c', 'm', 'e', 0, 80})

	f.Fuzz(func(_ *testing.T, replies []byte) {
		conn := scriptedServer{Reader: bytes.NewReader(replies), Writer: io.Discard}
		if Negotiate(conn, "alice", "secret") == nil {
			_ = Connect(conn, "acme.com:443")
		}
	})
}
