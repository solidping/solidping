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

// Budgets of wrong passwords (spec 2027-01-01-03). One per client address, one
// for every address against guesses spread over many of them. Anybody can spend
// the second one on purpose: it then blocks the password sign-in of that account
// for at most an hour. Passkeys, single sign-on, open sessions and the password
// reset do not go through them.
//
// Each is counted twice, on the account and on the folded spelling of what was
// typed. A spelling the database does not match (" alice@acme.com") names no
// account, yet a directory matches it, and a full budget there would tell that
// the account blocked under its exact spelling exists. Different accounts can
// share a folded spelling, so a right password never refills that count: it
// gives its own attempt back, and leaves a proof. Under a proof an attempt does
// not count on the spelling at all, or the owner of one account could fill, from
// one address, the count that blocks another.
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

	// loginProofKeyPrefix keys login_proof:<account>:<spelling>[:<sha256(ip)>],
	// set by a right password (for its address) and by a password reset (for
	// every address). Under it, only the budgets of the account apply.
	loginProofKeyPrefix = "login_proof:"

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

// loginBudget is one counter an attempt spends.
type loginBudget struct {
	key    string
	limit  int
	window time.Duration
	// spelling is true for a count on the folded spelling, skipped under a proof.
	spelling bool
}

// loginAttempt is one attempt taken from the budgets of an account.
type loginAttempt struct {
	userUID      string // empty when the identifier names nobody
	accountIPKey string // empty without a client address
	proofKey     string // of this address, empty without one
	spent        []string
}

// loginBudgetAccount names the account whose budget an attempt spends: the user
// when the identifier resolves to one, so its email and its username share it,
// otherwise a hash of the identifier as typed.
func loginBudgetAccount(identifier string, user *models.User) string {
	if user != nil {
		return user.UID
	}

	return sha256Hex(strings.ToLower(identifier))
}

// loginSpelling names the folded spelling of an identifier. The prefix keeps it
// apart from the accounts.
func loginSpelling(identifier string) string {
	return "spelling:" + sha256Hex(foldLoginIdentifier(identifier))
}

// foldLoginIdentifier reduces an identifier to what a directory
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

// loginBudgets lists what an attempt spends. The spelling comes first: it is
// what an unknown identifier and a known one have in common.
func loginBudgets(spelling, account, clientIP string) []loginBudget {
	budgets := make([]loginBudget, 0, 4)

	if clientIP != "" {
		address := ":" + sha256Hex(clientIP)
		budgets = append(budgets,
			loginBudget{loginAttemptIPKeyPrefix + spelling + address, loginAttemptsPerIP, loginAttemptIPWindow, true},
			loginBudget{loginAttemptIPKeyPrefix + account + address, loginAttemptsPerIP, loginAttemptIPWindow, false},
		)
	}

	return append(budgets,
		loginBudget{loginAttemptKeyPrefix + spelling, loginAttemptsPerAccount, loginAttemptWindow, true},
		loginBudget{loginAttemptKeyPrefix + account, loginAttemptsPerAccount, loginAttemptWindow, false},
	)
}

// takeLoginAttempt spends one attempt of every budget, before the password is
// looked at, so that parallel guesses each spend their own. Under a live proof it
// leaves the counts on the spelling alone. Without one, an address adds at most
// loginAttemptsPerIP per window to the count every address shares. It returns a
// *LoginLimitedError when a budget is empty.
func (s *Service) takeLoginAttempt(
	ctx context.Context, identifier string, user *models.User, clientIP string,
) (*loginAttempt, error) {
	account, spelling := loginBudgetAccount(identifier, user), loginSpelling(identifier)
	proof := loginProofKeyPrefix + account + ":" + spelling
	proofKeys := []string{proof}
	attempt := &loginAttempt{}

	if user != nil {
		attempt.userUID = user.UID
	}

	if clientIP != "" {
		address := ":" + sha256Hex(clientIP)
		attempt.accountIPKey = loginAttemptIPKeyPrefix + account + address
		attempt.proofKey = proof + address
		proofKeys = append(proofKeys, attempt.proofKey)
	}

	proven, err := s.hasLoginProof(ctx, proofKeys)
	if err != nil {
		return nil, err
	}

	budgets := loginBudgets(spelling, account, clientIP)
	for i := range budgets {
		if proven && budgets[i].spelling {
			continue
		}

		if err := s.spendLoginBudget(ctx, attempt, &budgets[i]); err != nil {
			// Nothing was guessed: the other budgets keep their attempt.
			s.returnLoginBudgets(ctx, attempt.spent)

			return nil, err
		}
	}

	return attempt, nil
}

// spendLoginBudget counts an attempt on a budget, or refuses it.
func (s *Service) spendLoginBudget(ctx context.Context, attempt *loginAttempt, budget *loginBudget) error {
	// The window is fixed: a right password must not keep older wrong ones
	// counted for longer.
	limited, err := s.db.BumpGlobalCounterInWindow(ctx, budget.key, budget.limit, budget.window)
	if err != nil {
		return fmt.Errorf("failed to count a sign-in attempt: %w", err)
	}

	if !limited {
		attempt.spent = append(attempt.spent, budget.key)

		return nil
	}

	return s.refuseLoginAttempt(ctx, budget)
}

// hasLoginProof tells whether one of the proofs is live.
func (s *Service) hasLoginProof(ctx context.Context, keys []string) (bool, error) {
	for _, key := range keys {
		entry, err := s.db.GetStateEntry(ctx, nil, key)
		if err != nil {
			return false, fmt.Errorf("failed to read a sign-in proof: %w", err)
		}

		if entry != nil {
			return true, nil
		}
	}

	return false, nil
}

// refuseLoginAttempt builds the *LoginLimitedError of an empty budget.
func (s *Service) refuseLoginAttempt(ctx context.Context, budget *loginBudget) error {
	entry, err := s.db.GetStateEntry(ctx, nil, budget.key)
	if err != nil {
		return fmt.Errorf("failed to read a sign-in budget: %w", err)
	}

	if entry == nil || entry.ExpiresAt == nil {
		// It opened again in between.
		return &LoginLimitedError{RetryAfter: time.Second}
	}

	// The end of the window identifies the block: recording it once is what
	// makes one audit event per block, across replicas.
	first, err := s.db.RaiseGlobalCounter(
		ctx, loginLimitNoticeKeyPrefix+budget.key, int(entry.ExpiresAt.Unix()), budget.window)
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
func (s *Service) giveBackLoginAttempt(
	ctx context.Context, attempt *loginAttempt, signedIn *models.User, byUsername bool, authMethod string,
) {
	// The client may be gone: its attempt is still not a wrong password.
	ctx = context.WithoutCancel(ctx)

	s.returnLoginBudgets(ctx, attempt.spent)

	if attempt.accountIPKey == "" || signedIn == nil ||
		(attempt.userUID != "" && attempt.userUID != signedIn.UID) {
		return
	}

	s.deleteLoginBudget(ctx, attempt.accountIPKey)

	// A username is chosen by its owner, and a wrong password goes on to the
	// directory, where the same name can be somebody else's.
	if byUsername && authMethod != AuthMethodLDAP && s.ldapEnabled() {
		return
	}

	s.setLoginProof(ctx, attempt.proofKey, loginAttemptIPWindow)
}

// setLoginProof lets an account past the count on a spelling. Best effort: the
// cost of a failure is to wait for the end of that count.
func (s *Service) setLoginProof(ctx context.Context, key string, ttl time.Duration) {
	if err := s.db.SetStateEntry(ctx, nil, key, &models.JSONMap{}, &ttl); err != nil {
		slog.WarnContext(ctx, "Failed to record a sign-in proof", "error", err)
	}
}

// clearLoginAttempts gives an account full budgets, from every address, after
// its password was reset. With a directory, its username keeps the count on its
// spelling, for the reason given in giveBackLoginAttempt: the email signs in.
func (s *Service) clearLoginAttempts(ctx context.Context, user *models.User) {
	s.deleteLoginBudget(ctx, loginAttemptKeyPrefix+user.UID)

	// LIKE treats "_" as a wildcard, which cannot match another account here:
	// the UID is part of the prefix.
	entries, err := s.db.ListStateEntries(ctx, nil, loginAttemptIPKeyPrefix+user.UID+":")
	if err != nil {
		slog.ErrorContext(ctx, "Failed to list the sign-in budgets of an account", "error", err, "userUid", user.UID)
	}

	for _, entry := range entries {
		s.deleteLoginBudget(ctx, entry.Key)
	}

	identifiers := []string{user.Email}
	if username := user.UsernameOrEmpty(); username != "" && !s.ldapEnabled() {
		identifiers = append(identifiers, username)
	}

	for _, identifier := range identifiers {
		s.setLoginProof(ctx, loginProofKeyPrefix+user.UID+":"+loginSpelling(identifier), loginAttemptWindow)
	}
}

// returnLoginBudgets gives one attempt back to each budget. Best effort: the
// cost of a failure is one attempt.
func (s *Service) returnLoginBudgets(ctx context.Context, keys []string) {
	for _, key := range keys {
		if err := s.db.ReturnGlobalCounter(ctx, key); err != nil {
			slog.WarnContext(ctx, "Failed to give back a sign-in attempt", "error", err)
		}
	}
}

// deleteLoginBudget makes a budget full again. Best effort, like
// returnLoginBudgets.
func (s *Service) deleteLoginBudget(ctx context.Context, key string) {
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
