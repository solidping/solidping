package auth

import (
	"fmt"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Service accounts: the user of an AI agent integration (spec 2026-12-11-12)
// and the one of the identity provider of an organization (spec 2026-12-30-03).
// They hold tokens created from their own page and nothing else: every path
// that signs a person in refuses them, so they never get a session, a password
// reset or a membership by invitation.

// ErrServiceAccount refuses to sign in a service account. It wraps
// ErrInvalidCredentials so every login path answers as for a wrong password.
var ErrServiceAccount = fmt.Errorf("%w: a service account cannot sign in", ErrInvalidCredentials)

// refuseServiceAccount returns ErrServiceAccount for a service account.
func refuseServiceAccount(user *models.User) error {
	if user.IsServiceAccount() {
		return ErrServiceAccount
	}

	return nil
}
