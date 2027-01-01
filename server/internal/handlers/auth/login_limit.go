package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// Budgets of wrong passwords (spec 2027-01-01-03). One per account and client
// address, one per account against guesses spread over many addresses. Anybody
// can spend the second one on purpose: it then blocks the password sign-in of
// that account for at most an hour. Passkeys, single sign-on, open sessions and
// the password reset do not go through it.
const (
	// loginAttemptIPKeyPrefix keys
	// login_attempt_ip:<account>:<sha256(ip)>.
	loginAttemptIPKeyPrefix = "login_attempt_ip:"
	loginAttemptsPerIP      = 10
	loginAttemptIPWindow    = 15 * time.Minute

	// loginAttemptKeyPrefix keys login_attempt:<account>.
	loginAttemptKeyPrefix   = "login_attempt:"
	loginAttemptsPerAccount = 100
	loginAttemptWindow      = time.Hour

	// loginLimitNoticeKeyPrefix keys, per budget, the end of the last block
	// that was written to the audit log.
	loginLimitNoticeKeyPrefix = "login_limit_notice:"
)

// LoginLimitedError refuses a password sign-in over its budget, whether the
// password is right or wrong. It wraps ErrRateLimited.
type LoginLimitedError struct {
	// RetryAfter is how long until the budget opens again.
	RetryAfter time.Duration
	// first is true on the first refusal since the budget ran out.
	first bool
}

// Error implements error.
func (e *LoginLimitedError) Error() string { return "too many failed sign-ins" }

// Unwrap makes it an ErrRateLimited.
func (e *LoginLimitedError) Unwrap() error { return ErrRateLimited }

// loginAttempt is one attempt taken from the budgets of an account.
type loginAttempt struct {
	userUID    string // empty when the identifier names nobody
	accountKey string
	ipKey      string // empty without a client address
}

// loginBudgetAccount names the account whose budget an attempt spends: the user
// when the identifier resolves to one, so its email and its username share it,
// otherwise a hash of the identifier.
func loginBudgetAccount(identifier string, user *models.User) string {
	if user != nil {
		return user.UID
	}

	return sha256Hex(foldLoginIdentifier(identifier))
}

// foldLoginIdentifier reduces an unresolved identifier to what a directory
// compares. Directories ignore case, repeated spaces, invisible characters and,
// for some, accents: each variant must not open a new budget on one entry.
func foldLoginIdentifier(identifier string) string {
	visible := strings.Map(func(char rune) rune {
		if unicode.In(char, unicode.Mn, unicode.Cf) {
			return -1
		}

		return unicode.ToLower(char)
	}, norm.NFKD.String(identifier))

	return strings.Join(strings.Fields(visible), " ")
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))

	return hex.EncodeToString(sum[:])
}

// takeLoginAttempt spends one attempt of both budgets, before the password is
// looked at, so that parallel guesses each spend their own. It returns a
// *LoginLimitedError when one of them is empty.
func (s *Service) takeLoginAttempt(
	ctx context.Context, identifier string, user *models.User, clientIP string,
) (*loginAttempt, error) {
	account := loginBudgetAccount(identifier, user)
	attempt := &loginAttempt{accountKey: loginAttemptKeyPrefix + account}

	if user != nil {
		attempt.userUID = user.UID
	}

	if clientIP != "" {
		attempt.ipKey = loginAttemptIPKeyPrefix + account + ":" + sha256Hex(clientIP)

		if err := s.spendLoginBudget(ctx, attempt.ipKey, loginAttemptsPerIP, loginAttemptIPWindow); err != nil {
			return nil, err
		}
	}

	if err := s.spendLoginBudget(ctx, attempt.accountKey, loginAttemptsPerAccount, loginAttemptWindow); err != nil {
		// Nothing was guessed: the address keeps its attempt.
		s.returnLoginBudget(ctx, attempt.ipKey)

		return nil, err
	}

	return attempt, nil
}

// spendLoginBudget counts one attempt at key, or refuses it.
func (s *Service) spendLoginBudget(ctx context.Context, key string, limit int, window time.Duration) error {
	limited, err := s.bumpCounter(ctx, key, limit, window)
	if err != nil {
		return fmt.Errorf("failed to count a sign-in attempt: %w", err)
	}

	if !limited {
		return nil
	}

	// A refused attempt does not extend the window, so its end is the one of
	// the last attempt that was counted.
	entry, err := s.db.GetStateEntry(ctx, nil, key)
	if err != nil {
		return fmt.Errorf("failed to read a sign-in budget: %w", err)
	}

	if entry == nil || entry.ExpiresAt == nil {
		// It opened again in between.
		return &LoginLimitedError{RetryAfter: time.Second}
	}

	// The end of the window identifies the block: recording it once is what
	// makes one audit event per block, across replicas.
	first, err := s.db.RaiseGlobalCounter(ctx, loginLimitNoticeKeyPrefix+key, int(entry.ExpiresAt.Unix()), window)
	if err != nil {
		return fmt.Errorf("failed to record an empty sign-in budget: %w", err)
	}

	return &LoginLimitedError{RetryAfter: max(time.Until(*entry.ExpiresAt), time.Second), first: first}
}

// giveBackLoginAttempt returns an attempt whose password was right. When it
// signs in the account it was counted on, the address also starts over with a
// full budget. Otherwise (a directory entry whose uid is the username of
// another account) it only gets this attempt back: a password of one's own must
// not refill the budget against somebody else.
func (s *Service) giveBackLoginAttempt(ctx context.Context, attempt *loginAttempt, signedIn *models.User) {
	// The client may be gone: its attempt is still not a wrong password.
	ctx = context.WithoutCancel(ctx)

	s.returnLoginBudget(ctx, attempt.accountKey)

	if signedIn == nil || (attempt.userUID != "" && attempt.userUID != signedIn.UID) {
		s.returnLoginBudget(ctx, attempt.ipKey)

		return
	}

	s.deleteLoginBudget(ctx, attempt.ipKey)
}

// clearLoginAttempts gives an account full budgets, from every address, after
// its password was reset.
func (s *Service) clearLoginAttempts(ctx context.Context, userUID string) {
	s.deleteLoginBudget(ctx, loginAttemptKeyPrefix+userUID)

	// LIKE treats "_" as a wildcard, which cannot match another account here:
	// the UID is part of the prefix.
	entries, err := s.db.ListStateEntries(ctx, nil, loginAttemptIPKeyPrefix+userUID+":")
	if err != nil {
		slog.ErrorContext(ctx, "Failed to list the sign-in budgets of an account", "error", err, "userUid", userUID)
	}

	for _, entry := range entries {
		s.deleteLoginBudget(ctx, entry.Key)
	}
}

// returnLoginBudget gives one attempt back. Best effort: the cost of a failure
// is one attempt. No key, nothing to do.
func (s *Service) returnLoginBudget(ctx context.Context, key string) {
	if key == "" {
		return
	}

	if err := s.db.ReturnGlobalCounter(ctx, key); err != nil {
		slog.WarnContext(ctx, "Failed to give back a sign-in attempt", "error", err)
	}
}

// deleteLoginBudget makes a budget full again. Best effort, like
// returnLoginBudget.
func (s *Service) deleteLoginBudget(ctx context.Context, key string) {
	if key == "" {
		return
	}

	if _, err := s.db.DeleteStateEntry(ctx, nil, key); err != nil {
		slog.WarnContext(ctx, "Failed to clear a sign-in budget", "error", err)
	}
}

// writeLoginLimited answers a sign-in over its budget. The text is the same
// whether or not the account exists.
func (h *Handler) writeLoginLimited(writer http.ResponseWriter, req *http.Request, limited *LoginLimitedError) error {
	// Rounded up: a client that waits exactly that long gets through.
	seconds := int((limited.RetryAfter + time.Second - 1) / time.Second)
	writer.Header().Set("Retry-After", strconv.Itoa(seconds))

	unit := "minutes"

	minutes := (seconds + 59) / 60
	if minutes == 1 {
		unit = "minute"
	}

	return h.WriteErrorErr(writer, req, http.StatusTooManyRequests, base.ErrorCodeRateLimited,
		fmt.Sprintf("Too many failed sign-ins. Try again in %d %s, or reset your password.", minutes, unit), limited)
}
