package checkvnc

import (
	"bytes"
	"io"
	"testing"
)

type scriptedServer struct {
	io.Reader
	io.Writer
}

// FuzzHandshake covers what a VNC server sends before authentication.
func FuzzHandshake(f *testing.F) {
	f.Add([]byte("RFB 003.003\n\x00\x00\x00\x02"))
	f.Add([]byte("RFB 003.008\n\x02\x01\x02"))
	f.Add([]byte("RFB 003.008\n\x00\x00\x00\x00\x04busy"))

	f.Fuzz(func(t *testing.T, stream []byte) {
		offer, err := handshake(scriptedServer{Reader: bytes.NewReader(stream), Writer: io.Discard})
		if err != nil {
			return
		}

		if len(offer.securityTypes) == 0 {
			t.Fatal("handshake passed without a security type")
		}

		_ = describeSecurityTypes(offer.securityTypes)
	})
}

// FuzzReadARDParams covers the key exchange of Apple Remote Desktop.
func FuzzReadARDParams(f *testing.F) {
	f.Add(append([]byte{0, 2, 0, 128}, bytes.Repeat([]byte{0x7f}, 256)...))

	f.Fuzz(func(t *testing.T, stream []byte) {
		params, err := readARDParams(bytes.NewReader(stream))
		if err == nil && params.prime.Sign() <= 0 {
			t.Fatalf("accepted the prime %v", params.prime)
		}
	})
}

// FuzzReadFrame covers the screen updates of a VNC server.
func FuzzReadFrame(f *testing.F) {
	raw := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 1, 0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8}
	f.Add(raw)
	f.Add([]byte{0, 0, 0, 1, 0, 1, 0, 1, 0, 2, 0, 2, 0, 0, 0, 1, 0, 0, 0, 0})
	f.Add(append([]byte{2, 3, 0, 0, 0, 0, 0, 0, 1, 'x'}, raw...))

	f.Fuzz(func(t *testing.T, stream []byte) {
		const width, height = 16, 8

		img, err := readFrame(bytes.NewReader(stream), width, height)
		if err == nil && (img.Bounds().Dx() != width || img.Bounds().Dy() != height) {
			t.Fatalf("frame of %v", img.Bounds())
		}
	})
}
