package jobtypes

import (
	"bytes"
	"log/slog"
	"net"
	"net/textproto"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/app/services"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// acceptingSMTP serves one SMTP session that accepts everything and returns
// its port.
func acceptingSMTP(t *testing.T) int {
	t.Helper()

	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })

	go func() {
		conn, acceptErr := lis.Accept()
		if acceptErr != nil {
			return
		}

		defer func() { _ = conn.Close() }()

		tp := textproto.NewConn(conn)
		_ = tp.PrintfLine("220 acme.test ESMTP")

		for {
			line, readErr := tp.ReadLine()
			if readErr != nil {
				return
			}

			switch strings.ToUpper(strings.SplitN(line, " ", 2)[0]) {
			case "DATA":
				_ = tp.PrintfLine("354 go ahead")

				if _, readErr = tp.ReadDotBytes(); readErr != nil {
					return
				}

				_ = tp.PrintfLine("250 2.0.0 Ok: queued as 4F2A1B")
			case "QUIT":
				_ = tp.PrintfLine("221 bye")

				return
			default:
				_ = tp.PrintfLine("250 OK")
			}
		}
	}()

	return lis.Addr().(*net.TCPAddr).Port //nolint:forcetypeassert // TCP listener
}

// TestEmailJobRun_LogsOneLineWithoutTheAddress sends through the job and the
// real sender: the address appears at no level, and a sent email is one INFO
// line that names the job, the template and the message.
func TestEmailJobRun_LogsOneLineWithoutTheAddress(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	formatter, err := email.NewFormatter()
	r.NoError(err)

	var buf bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sender := email.NewSender(&config.EmailConfig{
		Enabled: true, Host: "127.0.0.1", Port: acceptingSMTP(t), From: "noreply@acme.test",
		Protocol: "none", AuthType: "noauth",
	}, logger)

	run := &EmailJobRun{config: EmailJobConfig{
		To: []string{"alice@acme.com"}, Template: "registration.html",
		TemplateData: map[string]any{"ConfirmURL": "https://status.acme.com/confirm"},
	}}
	jctx := &jobdef.JobContext{
		Job:      &models.Job{UID: "job-1"},
		Services: &services.Registry{EmailSender: sender, EmailFormatter: formatter},
		Logger:   logger,
	}

	r.NoError(run.Run(t.Context(), jctx))
	r.Equal(true, jctx.Job.Output["sent"])

	logged := buf.String()
	r.NotContains(logged, "alice@acme.com")
	r.Contains(logged, "***@acme.com")
	r.Equal(1, strings.Count(logged, "level=INFO"))

	_, sent, found := strings.Cut(logged, `level=INFO msg="Email sent" `)
	r.True(found)
	r.Contains(sent, "template=registration.html")
	r.Contains(sent, "job_uid=job-1")
	r.Contains(sent, "messageId="+jctx.Job.Output["messageId"].(string)) //nolint:forcetypeassert // set by Run
	r.NotContains(sent, `subject=""`)
}
