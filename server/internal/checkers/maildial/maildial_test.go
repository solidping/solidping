package maildial

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

var errRefused = errors.New("refused")

func TestDial(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

	plain := httptest.NewServer(handler)
	t.Cleanup(plain.Close)

	secure := httptest.NewTLSServer(handler)
	t.Cleanup(secure.Close)

	tests := []struct {
		name      string
		opts      Options
		wantError string
	}{
		{name: "plain", opts: Options{Target: plain.Listener.Addr().String()}},
		{
			name: "implicit TLS",
			opts: Options{Target: secure.Listener.Addr().String(), ServerName: "example.com", ImplicitTLS: true},
		},
		{
			name: "untrusted certificate",
			opts: Options{
				Target: secure.Listener.Addr().String(), ServerName: "example.com", ImplicitTLS: true, TLSVerify: true,
			},
			wantError: "TLS handshake failed: ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			conn, took, err := Dial(ctx, &net.Dialer{}, tt.opts)
			r.Positive(took)

			if tt.wantError != "" {
				r.ErrorContains(err, tt.wantError)
				r.Nil(conn)

				return
			}

			r.NoError(err)
			r.NoError(conn.Close())
		})
	}
}

func TestDialRefused(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	server := httptest.NewServer(http.NotFoundHandler())
	target := server.Listener.Addr().String()
	server.Close()

	conn, _, err := Dial(t.Context(), &net.Dialer{}, Options{Target: target})
	r.Error(err)
	r.Nil(conn)
}

func TestFailure(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	res := Failure(t.Context(), errRefused, time.Now())
	r.Equal(checkerdef.StatusDown, res.Status)
	r.Equal("connection failed: refused", res.Output[checkerdef.OutputKeyError])

	expired, cancel := context.WithCancel(t.Context())
	cancel()

	res = Failure(expired, errRefused, time.Now())
	r.Equal(checkerdef.StatusTimeout, res.Status)
	r.Equal("connection timeout", res.Output[checkerdef.OutputKeyError])
}
