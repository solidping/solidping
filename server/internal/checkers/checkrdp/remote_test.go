package checkrdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

func openFake(t *testing.T, conn net.Conn) (RDPSession, error) {
	t.Helper()

	cfg := &RDPConfig{Host: "127.0.0.1", Username: "acme", Password: "secret"}
	cfg.Port = isolationtest.Listen(t, (&isolationtest.RDP{}).Serve(t))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)

	return openRDPSession(ctx, cfg, 800, 600, conn)
}

// Every method of a session, through its child process.
func TestRemoteSession(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	session, err := openFake(t, nil)
	r.NoError(err)

	ctx := t.Context()
	r.NoError(session.WaitForStable(ctx, 100*time.Millisecond))
	r.ErrorIs(session.WaitForChange(ctx, 100*time.Millisecond), ErrChangeTimedOut)
	r.NoError(session.Click(1, 2))
	r.NoError(session.RightClick(1, 2))
	r.NoError(session.DoubleClick(1, 2))
	r.NoError(session.Move(3, 4))
	r.NoError(session.Type("acme"))
	r.NoError(session.Key("ctrl+a"))
	r.ErrorIs(session.Key("acme"), ErrUnknownKey)

	pixel, err := session.Pixel(1, 1)
	r.NoError(err)
	r.Equal(PixelColor{R: 30, G: 20, B: 10}, pixel)

	_, err = session.Pixel(5000, 1)
	r.Error(err)

	hash, err := session.RegionHash(0, 0, 4, 4)
	r.NoError(err)
	r.NotZero(hash)

	capture, err := session.ScreenshotPNG()
	r.NoError(err)

	img, err := png.Decode(bytes.NewReader(capture))
	r.NoError(err)
	r.Equal(800, img.Bounds().Dx())

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	r.ErrorIs(session.WaitForChange(canceled, time.Minute), ErrChangeTimedOut)

	var authErr *AuthFailureError

	r.ErrorAs(session.WaitForStable(canceled, time.Minute), &authErr)
	r.Equal(AuthTimedOut, authErr.Reason)

	r.False(session.Closed())
	r.NoError(session.EndLogoff())
	r.True(session.Closed())
	r.NoError(session.EndLogoff())
	r.ErrorIs(session.Click(1, 2), ErrSessionDead)
	session.EndDisconnect()
}

// The caller's own connection is used for the first dial only.
func TestSessionDialerWithASuppliedConnection(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	port := isolationtest.Listen(t, (&isolationtest.RDP{}).Serve(t))

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	r.NoError(err)

	session, err := openFake(t, conn)
	r.NoError(err)
	session.EndDisconnect()
	r.True(session.Closed())

	client, server := net.Pipe()
	defer func() { _ = server.Close() }()

	dialer := sessionDialer(t.Context(), client)
	got, err := dialer.DialContext(t.Context(), "tcp", "")
	r.NoError(err)
	r.Equal(client, got)

	_, err = dialer.DialContext(t.Context(), "tcp", "")
	r.ErrorIs(err, errRedirectWithSuppliedConn)

	// A session that does not open closes it.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = openRDPSession(ctx, &RDPConfig{Host: "rdp.acme.com", Port: 3389}, 0, 0, client)
	r.Error(err)

	_, err = client.Write([]byte{1})
	r.ErrorIs(err, io.ErrClosedPipe)
}

// The errors callers test for keep their identity across the process.
func TestSessionErrorsCrossTheProcess(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	cross := func(err error) error {
		raw, jsonErr := json.Marshal(encodeSessionError(err))
		r.NoError(jsonErr)

		var got *remoteError

		r.NoError(json.Unmarshal(raw, &got))

		return got.Err()
	}

	r.NoError(cross(nil))

	for _, known := range sessionErrors {
		r.Equal(known, cross(known))

		wrapped := fmt.Errorf("%w: acme", known)
		r.ErrorIs(cross(wrapped), known)
		r.EqualError(cross(wrapped), wrapped.Error())
		r.ErrorIs(cross(fmt.Errorf("acme: %w", known)), known)
	}

	var authErr *AuthFailureError

	r.ErrorAs(cross(authFailuref(AuthServerDropped, io.EOF)), &authErr)
	r.Equal(AuthServerDropped, authErr.Reason)
	r.EqualError(cross(errors.New("acme")), "acme") //nolint:err113 // Test.
}

func TestSessionRequestsAreChecked(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	handler := sessionHandler(&rdpSession{})

	_, err := handler(t.Context(), methodClick, json.RawMessage("[]"))
	r.Error(err)

	got, err := handler(t.Context(), "acme", json.RawMessage("{}"))
	r.NoError(err)

	reply, ok := got.(*callReply)
	r.True(ok)
	r.ErrorContains(reply.Err.Err(), errUnknownMethod.Error())

	_, _, err = serveSession(t.Context(), json.RawMessage("[]"))
	r.Error(err)
}
