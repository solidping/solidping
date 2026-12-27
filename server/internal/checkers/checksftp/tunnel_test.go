package checksftp_test

import (
	"net"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checksftp"
	"github.com/fclairamb/solidping/server/internal/integrations/sshtunnel/sshtunneltest"
)

// A tunneled sftp check reaches its server through the tunnel dialer, by
// hostname, without any local lookup: `.invalid` never resolves locally, so a
// passing check proves the tunnel path.
func TestSFTPCheckThroughTunnel(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	srv := startFakeSFTPServer(t)
	bastion := sshtunneltest.Start(t)
	bastion.Forward("files.invalid:22", net.JoinHostPort(srv.host, strconv.Itoa(srv.port)))

	cfg := srv.config(srv.fingerprint)
	cfg.Host = "files.invalid"
	cfg.Port = 22
	cfg.Path = "/"

	ctx := checkerdef.WithTunnelDialer(t.Context(), bastion.Dialer(t))

	result, err := (&checksftp.SFTPChecker{}).Execute(ctx, cfg)
	r.NoError(err)
	r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)
	r.Equal("files.invalid", result.Output[checkerdef.OutputKeyHost])
	r.Equal(true, result.Output["tunneled"])
	r.Equal([]string{"files.invalid:22"}, bastion.Requested())
}

// The pin applies to the SFTP server behind the tunnel, not to the bastion.
func TestSFTPCheckThroughTunnelHostKeyMismatch(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	srv := startFakeSFTPServer(t)
	bastion := sshtunneltest.Start(t)
	bastion.Forward("files.invalid:22", net.JoinHostPort(srv.host, strconv.Itoa(srv.port)))

	cfg := srv.config(bastion.Fingerprint)
	cfg.Host = "files.invalid"
	cfg.Port = 22

	ctx := checkerdef.WithTunnelDialer(t.Context(), bastion.Dialer(t))

	result, err := (&checksftp.SFTPChecker{}).Execute(ctx, cfg)
	r.NoError(err)
	r.Equal(checkerdef.StatusDown, result.Status, "output: %v", result.Output)
	r.Contains(result.Output[checkerdef.OutputKeyError], "host key mismatch")
	r.Equal(srv.fingerprint, result.Output["host_key_fingerprint"])
}
