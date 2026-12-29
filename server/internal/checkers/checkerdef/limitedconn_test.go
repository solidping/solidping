package checkerdef_test

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

func TestLimitConn(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	client, server := net.Pipe()

	defer func() { _ = client.Close() }()

	go func() {
		_, _ = server.Write([]byte("abcdef"))
		_ = server.Close()
	}()

	reached := 0
	conn := checkerdef.LimitConn(client, 4)
	conn.OnLimit = func() { reached++ }

	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	r.NoError(err)
	r.Equal("abcd", string(buf[:n]))
	r.Zero(reached)

	_, err = conn.Read(buf)
	r.ErrorIs(err, checkerdef.ErrTooMuchData)
	r.Equal(1, reached)
}
