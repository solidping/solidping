package notifications

import (
	"context"

	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
	"github.com/fclairamb/solidping/server/internal/senderurl"
)

// ErrSenderURLInvalid is the sentinel every ValidateSenderURL rejection wraps.
var ErrSenderURLInvalid = senderurl.ErrInvalid

// ValidateSenderURL checks a sender URL against the egress policy, see
// senderurl.Validate.
func ValidateSenderURL(ctx context.Context, guard *egress.Guard, rawURL string) error {
	return senderurl.Validate(ctx, guard, rawURL)
}

// egressGuardFrom returns the process's outbound-connection policy for
// notification sender URLs, carried on jctx.Services.EgressGuard, or nil
// ("no policy") when jctx or jctx.Services is nil — the construction every
// sender's own unit tests use (a bare *jobdef.JobContext{Logger: ...}).
func egressGuardFrom(jctx *jobdef.JobContext) *egress.Guard {
	if jctx == nil || jctx.Services == nil {
		return nil
	}

	return jctx.Services.EgressGuard
}
