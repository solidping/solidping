package checkrdp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
	grdp "github.com/fclairamb/solidping/server/third_party/grdp"
	"github.com/fclairamb/solidping/server/third_party/grdp/core"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/lic"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/nla"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/t125"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/t125/ber"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/t125/gcc"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/t125/per"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/tpkt"
	"github.com/fclairamb/solidping/server/third_party/grdp/protocol/x224"
)

// The tests of the hardening of the vendored RDP library (spec
// 2026-12-29-02). They are here, in the main module, so that they run with the
// others.

// lastConnectionPacket is the last packet the server sends before the session
// is ready: connect, attach, two channels, license, demand active, then the
// four of the end of the sequence.
const lastConnectionPacket = 10

// Every packet of the connection sequence, cut at every size that matters: the
// login fails, in this process, and does not hang.
func TestLibraryTruncatedPackets(t *testing.T) {
	t.Parallel()

	for packet := 1; packet <= lastConnectionPacket; packet++ {
		// Without the X.224 header, without a payload, then inside of it.
		for _, size := range []int{4, 5, 7, 8, 10, 13, 15, 17, 20, 24, 28} {
			t.Run(fmt.Sprintf("packet %d cut to %d", packet, size), func(t *testing.T) {
				t.Parallel()

				server := &isolationtest.RDP{CutPacket: packet, CutTo: size}
				addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(isolationtest.Listen(t, server.Serve(t))))
				client := grdp.NewRdpClient(addr, 800, 600, func(target string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(t.Context(), "tcp", target)
				})

				defer client.Close()

				start := time.Now()
				err := client.Login("", "acme", "secret")
				require.Less(t, time.Since(start), 20*time.Second)

				if server.WasCut() {
					require.Error(t, err)
				} else {
					require.NoError(t, err, "the packet is shorter than that: nothing was cut")
				}
			})
		}
	}
}

// stack is the first two layers of the library over a pipe.
func stack(t *testing.T) (*tpkt.TPKT, net.Conn, chan error) {
	t.Helper()

	client, server := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })

	failed := make(chan error, 4)
	layer := tpkt.New(core.NewSocketLayer(client, "rdp.acme.com"), nla.NewNTLMv2("", "acme", "secret"))
	top := x224.New(layer)
	top.On("error", func(err error) { failed <- err })

	go func() { _, _ = io.Copy(io.Discard, server) }()

	require.NoError(t, top.Connect())

	return layer, server, failed
}

func requireFailure(t *testing.T, failed <-chan error, text string) {
	t.Helper()

	select {
	case err := <-failed:
		require.ErrorContains(t, err, text)
	case <-time.After(10 * time.Second):
		require.Fail(t, "no error event")
	}
}

func TestLibraryReadLoop(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		packet []byte
		text   string
	}{
		"empty confirm":            {[]byte{3, 0, 0, 4}, "empty connection confirm"},
		"truncated confirm":        {[]byte{3, 0, 0, 5, 14}, "EOF"},
		"length below the header":  {[]byte{3, 0, 0, 3}, "invalid packet size 3"},
		"empty fast path":          {[]byte{0, 0}, "invalid packet size -2"},
		"fast path without a user": {[]byte{0, 3, 1}, "no listener"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, server, failed := stack(t)
			_, err := server.Write(tt.packet)
			require.NoError(t, err)
			requireFailure(t, failed, tt.text)
		})
	}

	// The connection ends in the middle of a fast path packet.
	for _, packet := range [][]byte{{0, 0x81}, {0, 9, 1}, {3, 0}, {3, 0, 0, 9, 1}} {
		_, server, failed := stack(t)
		_, err := server.Write(packet)
		require.NoError(t, err)
		require.NoError(t, server.Close())
		requireFailure(t, failed, "EOF")
	}
}

// A panic in a listener is the error event, not the end of the process.
func TestLibraryReadLoopRecovers(t *testing.T) {
	t.Parallel()

	layer, server, failed := stack(t)
	layer.On("data", func([]byte) { panic("acme parser bug") })

	// Plain RDP security, then any packet.
	_, err := server.Write([]byte{3, 0, 0, 11, 6, 0xd0, 0, 0, 0, 0, 0})
	require.NoError(t, err)
	requireFailure(t, failed, "invalid data from the server: read loop: acme parser bug")
}

// What another goroutine reports ends the connection with its error.
func TestLibraryFail(t *testing.T) {
	t.Parallel()

	layer, _, failed := stack(t)
	core.Go("graphics", layer.Fail, func() { panic("acme decoder bug") })
	requireFailure(t, failed, "invalid data from the server: graphics: acme decoder bug")
}

func TestLibraryReadBytes(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	_, err := core.ReadBytes(-1, strings.NewReader("abc"))
	r.ErrorIs(err, core.ErrInvalidLength)

	// Announced: 1 TiB. Reserving it would panic or end the process.
	got, err := core.ReadBytes(1<<40, strings.NewReader("abc"))
	r.ErrorIs(err, io.ErrUnexpectedEOF)
	r.Equal("abc", string(got))

	_, err = core.ReadBytes(1<<40, strings.NewReader(""))
	r.ErrorIs(err, io.EOF)

	big := strings.Repeat("x", 100_000)
	got, err = core.ReadBytes(len(big), strings.NewReader(big))
	r.NoError(err)
	r.Len(got, len(big))

	results := make(chan error, 1)
	core.StartReadBytes(4, strings.NewReader("ab"), func(_ []byte, err error) { results <- err })
	r.ErrorIs(<-results, io.ErrUnexpectedEOF)
}

func TestLibraryParsers(t *testing.T) {
	t.Parallel()

	longCert := binary.LittleEndian.AppendUint32([]byte{2, 0, 0, 0, 1, 0, 0, 0}, 0xffffffff)
	manyCerts := binary.LittleEndian.AppendUint32([]byte{2, 0, 0, 0}, 0xffffffff)
	security := binary.LittleEndian.AppendUint32([]byte{1, 0, 0, 0, 1, 0, 0, 0}, 0xffffffff)
	security = binary.LittleEndian.AppendUint32(security, 0xffffffff)
	license := append(make([]byte, 32+4), 0xff, 0xff, 0xff, 0x7f)

	parsers := map[string]struct {
		parse  func(io.Reader) error
		inputs [][]byte
	}{
		"connect response": {
			func(r io.Reader) error {
				_, err := t125.ReadConnectResponse(r)

				return err
			},
			[][]byte{
				nil,
				{0x7f},
				{0x7f, 0x66},
				{0x7f, 0x66, 3, 0x0a, 1, 0},
				{0x7f, 0x66, 3, 0x0a, 1, 0, 2, 1, 0},
				{0x7f, 0x66, 9, 0x0a, 1, 0, 2, 1, 0, 0x30, 0},
			},
		},
		"BER length": {
			func(r io.Reader) error {
				_, err := ber.ReadLength(r)

				return err
			},
			[][]byte{nil, {0x81}, {0x82, 1}, {0x84, 1, 1, 1, 1}},
		},
		"PER length": {
			func(r io.Reader) error {
				_, err := per.ReadLength(r)

				return err
			},
			[][]byte{nil, {0x81}},
		},
		"server certificate": {
			(&gcc.ServerCertificate{}).Unpack,
			[][]byte{nil, {1, 0, 0, 0}, {2, 0, 0, 0}, {2, 0, 0, 0, 0, 0, 0, 0}, {2, 0, 0, 0, 1, 0, 0, 0}, manyCerts, longCert},
		},
		"security data": {
			(&gcc.ServerSecurityData{}).Unpack,
			[][]byte{{1, 0, 0, 0, 1, 0, 0, 0}, security},
		},
		"license request": {
			func(r io.Reader) error { return (&lic.ServerLicenseRequest{}).Unpack(r) },
			[][]byte{nil, make([]byte, 32), make([]byte, 36), license, make([]byte, 44), make([]byte, 46), make([]byte, 50)},
		},
	}

	for name, tt := range parsers {
		for _, input := range tt.inputs {
			require.Error(t, tt.parse(bytes.NewReader(input)), "%s % x", name, input)
		}
	}

	// These have no error to return.
	conference := []byte{0, 5, 0, 0x14, 0x7c, 0, 1, 0x2a, 0x14, 0x76, 0x0a, 1, 1, 0, 1, 0xc0, 0, 'M', 'c', 'D', 'n'}
	for _, blocks := range [][]byte{
		nil, {4}, {4, 1, 0x0c, 0, 0}, {4, 1, 0x0c, 3, 0}, {4, 1, 0x0c, 99, 0}, {9, 1, 0x0c, 9, 0, 1},
	} {
		require.Empty(t, gcc.ReadConferenceCreateResponse(append(append([]byte{}, conference...), blocks...)), "% x", blocks)
	}

	_, err := (&gcc.X509CertificateChain{}).GetPublicKey()
	require.Error(t, err)

	packet := lic.ReadLicensePacket(bytes.NewReader([]byte{1, 0, 0, 0}))
	require.Empty(t, packet.LicensingMessage)
}

// The offsets of an NTLM challenge come from the server.
func TestLibraryNTLMChallenge(t *testing.T) {
	t.Parallel()

	challenge := func(nameLen, infoLen uint16, offset uint32) []byte {
		out := append([]byte("NTLMSSP\x00"), 2, 0, 0, 0)
		out = binary.LittleEndian.AppendUint16(out, nameLen)
		out = binary.LittleEndian.AppendUint16(out, nameLen)
		out = binary.LittleEndian.AppendUint32(out, offset)
		out = append(out, make([]byte, 4+8+8)...)
		out = binary.LittleEndian.AppendUint16(out, infoLen)
		out = binary.LittleEndian.AppendUint16(out, infoLen)
		out = binary.LittleEndian.AppendUint32(out, offset)

		return append(out, 1, 0, 0xff, 0xff) // An AV pair longer than the message.
	}

	for _, message := range [][]byte{
		challenge(4, 0, 0), challenge(0, 4, 0xffffffff), challenge(0xffff, 0xffff, 48), challenge(4, 4, 48),
	} {
		require.NotPanics(t, func() {
			client := nla.NewNTLMv2("", "acme", "secret")
			client.GetNegotiateMessage()

			auth, security := client.GetAuthenticateMessage(message)
			require.NotNil(t, auth)
			require.NotNil(t, security)
		})
	}

	auth, _ := nla.NewNTLMv2("", "acme", "secret").GetAuthenticateMessage([]byte("NTLM"))
	require.Nil(t, auth)
}

func TestInvalidDataIsNamed(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	//nolint:err113 // Test.
	err := classifyLoginError(errors.New("[connection err] x224: truncated data packet of 0 bytes"))

	var authErr *AuthFailureError

	r.ErrorAs(err, &authErr)
	r.Equal(AuthServerDropped, authErr.Reason)
	r.ErrorContains(err, "the server sent invalid RDP data")

	// A dropped connection on the desktop is not a settled screen.
	session := &rdpSession{lastBitmap: time.Now().Add(-time.Hour)}
	r.NoError(session.WaitForStable(t.Context(), time.Second))
	session.recordFailure(io.EOF)
	session.recordFailure(io.ErrClosedPipe)
	r.ErrorAs(session.WaitForStable(t.Context(), time.Second), &authErr)
	r.Equal(AuthServerDropped, authErr.Reason)
	r.ErrorIs(authErr, io.EOF)
}
