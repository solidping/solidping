package checkvnc

import (
	"bytes"
	"testing"
)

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
