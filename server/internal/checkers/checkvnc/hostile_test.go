package checkvnc

import (
	"bufio"
	"image"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestSessionEmptyCopyRect sends a copy of an empty area from outside the
// framebuffer. The update loop runs in its own goroutine, where a panic ends
// the whole process: the session must go on with the next update.
func TestSessionEmptyCopyRect(t *testing.T) {
	t.Parallel()

	push := make(chan []byte, 2)
	session, _ := openControlSession(t, push)

	push <- []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 1, 0xff, 0xff, 0xff, 0xff}
	push <- rawUpdate(0, 0, 1, 1, 1, 2, 3)

	require.Eventually(t, func() bool {
		pixel, err := session.Pixel(0, 0)

		return err == nil && pixel == PixelColor{R: 3, G: 2, B: 1}
	}, 5*time.Second, 10*time.Millisecond)
}

// TestReadLoopPanicEndsSession gives the update loop a reader that
// panics: the panic must end the session, not the process.
func TestReadLoopPanicEndsSession(t *testing.T) {
	t.Parallel()

	client, server := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })

	session := &vncSession{
		conn: newBufferedConn(client), reader: bufio.NewReader(panickingReader{}),
		shown: image.NewRGBA(image.Rect(0, 0, 1, 1)),
	}

	session.readLoop()

	require.True(t, session.Closed())
	require.ErrorIs(t, session.readErr, errUpdatePanic)
}

type panickingReader struct{}

func (panickingReader) Read([]byte) (int, error) { panic("hostile message") }
