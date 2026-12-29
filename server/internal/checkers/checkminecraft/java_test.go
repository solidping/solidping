package checkminecraft

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

// What a server can answer to the status request instead of a status (spec
// 2026-12-29-02).
func TestQueryJavaHostileReply(t *testing.T) {
	t.Parallel()

	// A valid packet around a string that announces 1 GiB.
	oversizedString := statusPacket(binary.AppendUvarint(nil, 1<<30))

	tests := map[string]struct {
		reply   []byte
		wantErr error
	}{
		"nothing":            {nil, errStatusInvalid},
		"oversized packet":   {binary.AppendUvarint(nil, 1<<31), errStatusTooLarge},
		"oversized string":   {oversizedString, errStatusTooLarge},
		"endless length":     {[]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, errStatusInvalid},
		"truncated packet":   {[]byte{100, 0, 90, '{'}, errStatusInvalid},
		"empty packet":       {[]byte{0}, errStatusInvalid},
		"another packet":     {[]byte{1, 7}, errStatusInvalid},
		"truncated string":   {[]byte{3, 0, 90, '{'}, errStatusInvalid},
		"not JSON":           {[]byte{3, 0, 1, '{'}, errStatusInvalid},
		"no status at all":   {[]byte("HTTP/1.1 400 Bad Request\r\n\r\n"), errStatusInvalid},
		"length, no content": {[]byte{100}, errStatusInvalid},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			port := isolationtest.Listen(t, func(conn net.Conn) {
				_, _ = conn.Read(make([]byte, 512))
				_, _ = conn.Write(tt.reply)
			})

			_, err := queryJava(t.Context(), "127.0.0.1", port, 5*time.Second)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

// The request, byte for byte, and a name that has no SRV record.
func TestQueryJavaRequest(t *testing.T) {
	t.Parallel()

	const reply = `{"version":{"name":"1.21","protocol":767},"players":{"max":5,"online":1},"description":"hi"}`

	requests := make(chan []byte, 2)
	port := isolationtest.Listen(t, func(conn net.Conn) {
		request := make([]byte, 20)
		_, _ = io.ReadFull(conn, request)
		requests <- request

		_, _ = conn.Write(statusPacket(append(binary.AppendUvarint(nil, uint64(len(reply))), reply...)))
	})

	status, err := queryJava(t.Context(), "localhost", port, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, "1.21", status.Version.Name)
	require.Equal(t, 767, status.Version.Protocol)

	want := append([]byte{19, 0, 0xff, 0xff, 0xff, 0xff, 0x0f, 9}, "localhost"...)
	want = append(want, byte(port>>8), byte(port), 1)
	require.Equal(t, want, <-requests)
}

func TestChatText(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		component any
		want      string
	}{
		"string": {"hi", "hi"},
		"object": {map[string]any{"text": "a", "extra": []any{"b", map[string]any{"text": "c"}}}, "abc"},
		"key":    {map[string]any{"translate": "multiplayer.motd"}, "multiplayer.motd"},
		"number": {12.0, ""},
		"none":   {nil, ""},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, chatText(tt.component))
		})
	}
}
