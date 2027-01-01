package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/utils/passwords"
)

const (
	limitEmail   = "alice@acme.com"
	limitAddress = "192.0.2.10"
)

// limitWorld is a service with one password account, also named "alice".
type limitWorld struct {
	*emailChangeFixture
	ctx context.Context //nolint:containedctx // test fixture
}

func newLimitWorld(t *testing.T) *limitWorld {
	t.Helper()

	f, ctx := newEmailChangeFixture(t, limitEmail)
	setUsernameRow(t, ctx, f.db, f.user.UID, "alice")
	skipWrongPasswordHashes(f.svc)

	return &limitWorld{emailChangeFixture: f, ctx: ctx}
}

// skipWrongPasswordHashes makes a refusal cheap: the windows run on the real
// clock, and a hundred hashes take minutes on a busy machine.
func skipWrongPasswordHashes(svc *Service) {
	svc.hashPassword = func(string) (string, error) { return "", nil }
	svc.verifyPassword = func(password, hash string) bool {
		return !strings.HasPrefix(password, "wrong") && passwords.Verify(password, hash)
	}
}

func (w *limitWorld) login(identifier, password, clientIP string) error {
	_, err := w.svc.Login(w.ctx, emailChangeOrg, identifier, password, Context{ClientIP: clientIP})

	return err
}

// miss types wrong passwords that are all checked.
func (w *limitWorld) miss(t *testing.T, identifier, clientIP string, times int) {
	t.Helper()

	for i := range times {
		require.ErrorIs(t, w.login(identifier, "wrong-password", clientIP), ErrInvalidCredentials, "attempt %d", i+1)
	}
}

// requireLimited checks a refusal and how long it says to wait: what is left of
// the window since its first attempt.
func requireLimited(t *testing.T, err error, window time.Duration) {
	t.Helper()

	require.ErrorIs(t, err, ErrRateLimited)

	var limited *LoginLimitedError

	require.ErrorAs(t, err, &limited)
	require.LessOrEqual(t, limited.RetryAfter, window)
	require.Greater(t, limited.RetryAfter, window/2)
	require.ErrorContains(t, err, "too many failed sign-ins")
}

func (w *limitWorld) attemptsOf(t *testing.T, key string) int {
	t.Helper()

	entry, err := w.db.GetStateEntry(w.ctx, nil, key)
	require.NoError(t, err)

	return models.CounterValue(entry)
}

func TestLoginLimitPerAddress(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)
	w.miss(t, limitEmail, limitAddress, loginAttemptsPerIP)

	requireLimited(t, w.login(limitEmail, "wrong-password", limitAddress), loginAttemptIPWindow)
	requireLimited(t, w.login(limitEmail, emailChangePassword, limitAddress), loginAttemptIPWindow)

	// Another address is not blocked.
	require.NoError(t, w.login(limitEmail, emailChangePassword, "192.0.2.11"))
	requireLimited(t, w.login(limitEmail, emailChangePassword, limitAddress), loginAttemptIPWindow)
}

// TestLoginRightPasswordRefillsTheAddress is the positive control.
func TestLoginRightPasswordRefillsTheAddress(t *testing.T) {
	t.Parallel()

	for _, identifier := range []string{limitEmail, "alice"} {
		t.Run(identifier, func(t *testing.T) {
			t.Parallel()

			w := newLimitWorld(t)
			w.miss(t, identifier, limitAddress, loginAttemptsPerIP-1)
			require.NoError(t, w.login(identifier, emailChangePassword, limitAddress))

			w.miss(t, identifier, limitAddress, loginAttemptsPerIP)
			requireLimited(t, w.login(identifier, "wrong-password", limitAddress), loginAttemptIPWindow)

			// The account keeps its wrong passwords, and only those.
			require.Equal(t, 2*loginAttemptsPerIP-1, w.attemptsOf(t, loginAttemptKeyPrefix+w.user.UID))
		})
	}
}

// TestLoginRightPasswordKeepsTheWindow: a right password does not keep older
// wrong ones counted for longer, or an account that signs in every hour would
// collect its typos until they block it.
func TestLoginRightPasswordKeepsTheWindow(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newLimitWorld(t)
	w.miss(t, limitEmail, limitAddress, 1)

	accountKey := loginAttemptKeyPrefix + w.user.UID
	// What each count ends at: the first right password lifts the spelling's.
	want := map[string]int{
		accountKey: loginAttemptsPerAccount - 1,
		loginAttemptKeyPrefix + loginSpelling(limitEmail): loginAttemptsPerAccount - 2,
	}
	age := func(count int, left time.Duration) {
		for key := range want {
			r.NoError(w.db.SetStateEntry(w.ctx, nil, key, models.NewCounterValue(count), &left))
		}
	}

	// All but one attempt were spent 50 minutes ago.
	age(loginAttemptsPerAccount-2, 10*time.Minute)
	r.NoError(w.login(limitEmail, emailChangePassword, limitAddress))
	w.miss(t, limitEmail, limitAddress, 1)
	r.NoError(w.login(limitEmail, emailChangePassword, limitAddress))

	for key, count := range want {
		entry, err := w.db.GetStateEntry(w.ctx, nil, key)
		r.NoError(err)
		r.Equal(count, models.CounterValue(entry))
		r.WithinDuration(time.Now().Add(10*time.Minute), *entry.ExpiresAt, time.Minute)
	}

	// At the end of that hour they are all forgotten.
	age(loginAttemptsPerAccount-1, -time.Minute)
	w.miss(t, limitEmail, limitAddress, 2)
	r.Equal(2, w.attemptsOf(t, accountKey))
}

func TestLoginLimitPerAccount(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)
	for i := range loginAttemptsPerAccount {
		w.miss(t, limitEmail, fmt.Sprintf("198.51.100.%d", i), 1)
	}

	requireLimited(t, w.login(limitEmail, "wrong-password", limitAddress), loginAttemptWindow)
	requireLimited(t, w.login("alice", emailChangePassword, limitAddress), loginAttemptWindow)

	// A refused attempt guessed nothing: it costs the address nothing.
	require.Zero(t, w.attemptsOf(t, loginAttemptIPKeyPrefix+w.user.UID+":"+sha256Hex(limitAddress)))

	// Another account is not blocked.
	require.ErrorIs(t, w.login("bob@acme.com", "wrong-password", limitAddress), ErrInvalidCredentials)
}

func TestLoginLimitIsSharedByEmailAndUsername(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)
	w.miss(t, limitEmail, limitAddress, loginAttemptsPerIP/2)
	w.miss(t, "ALICE", limitAddress, loginAttemptsPerIP/2)

	for _, identifier := range []string{limitEmail, "Alice@Acme.com", "alice", " Alice "} {
		requireLimited(t, w.login(identifier, emailChangePassword, limitAddress), loginAttemptIPWindow)
	}
}

// TestLoginLimitSaysNothingOfTheAccount: known and unknown identifiers get the
// same answers at the same counts.
func TestLoginLimitSaysNothingOfTheAccount(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newLimitWorld(t)
	answers := func(identifier string) []string {
		got := make([]string, 0, loginAttemptsPerIP+1)

		for range loginAttemptsPerIP + 1 {
			rec := postLogin(t, w.ctx, w.handler, identifier, "wrong-password")
			got = append(got, fmt.Sprint(rec.Code, rec.Body.String()))

			if rec.Code == http.StatusTooManyRequests {
				r.NotEmpty(rec.Header().Get("Retry-After"))
			}
		}

		return got
	}

	known := answers(limitEmail)
	r.Contains(known[loginAttemptsPerIP-1], "401")
	r.Contains(known[loginAttemptsPerIP], "429")
	r.Contains(known[loginAttemptsPerIP], "Try again in 15 minutes, or reset your password.")

	for _, unknown := range []string{"nobody@acme.com", "nobody", "not a name!"} {
		r.Equal(known, answers(unknown), unknown)
	}
}

// limitSpellings are ways to type an identifier that a directory reads as one.
// The database only matches some of them.
func limitSpellings(identifier string) []string {
	return []string{
		identifier,
		strings.ToUpper(identifier),
		"  " + identifier + " ",
		identifier[:1] + "\u0301" + identifier[1:],
		identifier[:2] + "\u00ad" + identifier[2:],
	}
}

// TestLoginLimitSpellingsSayNothingOfTheAccount: whatever the spelling that
// spent a budget and the one tried after it, a known identifier and an unknown
// one get the same answer.
func TestLoginLimitSpellingsSayNothingOfTheAccount(t *testing.T) {
	t.Parallel()

	for known, unknown := range map[string]string{limitEmail: "nobody@acme.com", "alice": "nobody"} {
		for spent := range limitSpellings(known) {
			t.Run(fmt.Sprint(known, " spelling ", spent), func(t *testing.T) {
				t.Parallel()

				w := newLimitWorld(t)
				answers := func(identifier string) []string {
					spellings := limitSpellings(identifier)
					for range loginAttemptsPerIP {
						rec := postLogin(t, w.ctx, w.handler, spellings[spent], "wrong-password")
						require.Equal(t, http.StatusUnauthorized, rec.Code)
					}

					got := make([]string, 0, len(spellings))

					for _, spelling := range spellings {
						rec := postLogin(t, w.ctx, w.handler, spelling, "wrong-password")
						require.Equal(t, http.StatusTooManyRequests, rec.Code, "%q", spelling)
						got = append(got, rec.Body.String())
					}

					return got
				}

				require.Equal(t, answers(unknown), answers(known))
			})
		}
	}
}

// TestLoginAccountLimitSpellings is the same for the budget of every address.
func TestLoginAccountLimitSpellings(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)

	for _, identifier := range []string{limitEmail, "nobody@acme.com"} {
		spellings := limitSpellings(identifier)
		for i := range loginAttemptsPerAccount {
			w.miss(t, spellings[i%len(spellings)], fmt.Sprintf("198.51.100.%d", i), 1)
		}

		for _, spelling := range spellings {
			requireLimited(t, w.login(spelling, "wrong-password", limitAddress), loginAttemptWindow)
		}
	}
}

func TestLoginLimitedAnswerInTheSingular(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)

	for retryAfter, want := range map[time.Duration][2]string{
		100 * time.Millisecond: {"1", "in 1 minute,"},
		time.Minute:            {"60", "in 1 minute,"},
		61 * time.Second:       {"61", "in 2 minutes,"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(w.ctx, http.MethodPost, "/api/v1/auth/login", http.NoBody)
		require.NoError(t, w.handler.writeLoginLimited(rec, req, &LoginLimitedError{RetryAfter: retryAfter}))
		require.Equal(t, want[0], rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), want[1])
	}
}

// TestLoginLimitHoldsInParallel: parallel guesses each spend an attempt before
// the password is checked.
func TestLoginLimitHoldsInParallel(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)
	hash := "stored"
	require.NoError(t, w.db.UpdateUser(w.ctx, w.user.UID, &models.UserUpdate{PasswordHash: &hash}))

	var checked, refused atomic.Int32

	w.svc.verifyPassword = func(_, stored string) bool {
		if stored == hash {
			checked.Add(1)
		}

		return false
	}

	var wg sync.WaitGroup

	for range 2 * loginAttemptsPerIP {
		wg.Go(func() {
			if errors.Is(w.login(limitEmail, "wrong-password", limitAddress), ErrRateLimited) {
				refused.Add(1)
			}
		})
	}

	wg.Wait()
	require.Equal(t, int32(loginAttemptsPerIP), checked.Load())
	require.Equal(t, int32(loginAttemptsPerIP), refused.Load())
}

// TestLoginLimitProtectsTheDirectory: over the budget nothing reaches LDAP,
// whatever the spelling of the identifier.
func TestLoginLimitProtectsTheDirectory(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	dir, svc, _, ctx := usernameLDAPLogin(t, "(uid=%s)")
	login := func(identifier, password string) error {
		_, err := svc.Login(ctx, "", identifier, password, Context{ClientIP: limitAddress})

		return err
	}

	for range loginAttemptsPerIP {
		r.ErrorIs(login("alice", "wrong"), ErrInvalidCredentials)
	}

	connections, binds := dir.contacts()
	r.Equal(loginAttemptsPerIP, binds)

	for _, identifier := range []string{"alice", " ALICE  ", "al\u00adice", "\u00e0lice"} {
		requireLimited(t, login(identifier, "directory-password"), loginAttemptIPWindow)
	}

	connectionsAfter, bindsAfter := dir.contacts()
	r.Equal(connections, connectionsAfter)
	r.Equal(binds, bindsAfter)
}

// TestLoginOwnDirectoryPasswordDoesNotRefillAnother: the directory's alice is
// not the account whose username is "alice". Signing in as herself must not
// give her more guesses on that account.
func TestLoginOwnDirectoryPasswordDoesNotRefillAnother(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	_, svc, dbSvc, ctx := usernameLDAPLogin(t, "(uid=%s)")
	victim := models.NewUser("other@acme.com")
	hash := "$plaintext$victim-password"
	victim.PasswordHash = &hash
	r.NoError(dbSvc.CreateUser(ctx, victim))
	setUsernameRow(t, ctx, dbSvc, victim.UID, "alice")

	login := func(password string) (*LoginResponse, error) {
		return svc.Login(ctx, "", "alice", password, Context{ClientIP: limitAddress})
	}

	for range loginAttemptsPerIP - 1 {
		_, err := login("wrong")
		r.ErrorIs(err, ErrInvalidCredentials)
	}

	// It spends nothing either.
	for range 2 {
		resp, err := login("directory-password")
		r.NoError(err)
		r.NotEqual(victim.UID, resp.User.UID)
	}

	_, err := login("wrong")
	r.ErrorIs(err, ErrInvalidCredentials)
	_, err = login("directory-password")
	requireLimited(t, err, loginAttemptIPWindow)
}

// TestLoginOwnAccountDoesNotRefillTheDirectory: an account whose username or
// email reads like a directory entry of somebody else cannot sign in, or reset
// its password, to get more guesses on that entry.
func TestLoginOwnAccountDoesNotRefillTheDirectory(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct{ own, guess string }{
		"username":            {"alice", "alice"},
		"email that looks so": {"alice@\u00e0cme.com", " alice@acme.com"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			dir, svc, dbSvc, ctx := usernameLDAPLogin(t, "(uid=%s)")
			mallory := models.NewUser("alice@\u00e0cme.com")
			hash := "$plaintext$own-password"
			mallory.PasswordHash = &hash
			r.NoError(dbSvc.CreateUser(ctx, mallory))
			setUsernameRow(t, ctx, dbSvc, mallory.UID, "alice")

			login := func(identifier, password string) error {
				_, err := svc.Login(ctx, "", identifier, password, Context{ClientIP: limitAddress})

				return err
			}

			for range loginAttemptsPerIP - 1 {
				r.ErrorIs(login(tt.guess, "wrong"), ErrInvalidCredentials)
			}

			r.NoError(login(tt.own, "own-password"))

			mallory, err := dbSvc.GetUser(ctx, mallory.UID)
			r.NoError(err)
			svc.clearLoginAttempts(ctx, mallory)

			r.ErrorIs(login(tt.guess, "wrong"), ErrInvalidCredentials)
			_, binds := dir.contacts()

			requireLimited(t, login(tt.guess, "wrong"), loginAttemptIPWindow)

			_, after := dir.contacts()
			r.Equal(binds, after)
		})
	}
}

// TestLoginOwnAccountDoesNotBlockAnother: the owner of an account whose email
// folds to somebody else's cannot fill the count they share from one address.
func TestLoginOwnAccountDoesNotBlockAnother(t *testing.T) {
	t.Parallel()

	const ownEmail = "alice@\u00e0cme.com"

	setup := func(t *testing.T) (*limitWorld, string) {
		t.Helper()

		w := newLimitWorld(t)
		mallory := models.NewUser(ownEmail)
		mallory.PasswordHash = w.user.PasswordHash
		require.NoError(t, w.db.CreateUser(w.ctx, mallory))
		require.Equal(t, loginSpelling(limitEmail), loginSpelling(ownEmail))

		return w, loginProofKeyPrefix + mallory.UID + ":" + loginSpelling(ownEmail) + ":" + sha256Hex(limitAddress)
	}
	sharedKey := loginAttemptKeyPrefix + loginSpelling(limitEmail)
	sharedIPKey := loginAttemptIPKeyPrefix + loginSpelling(limitEmail) + ":" + sha256Hex(limitAddress)

	t.Run("with a proof", func(t *testing.T) {
		t.Parallel()

		w, _ := setup(t)
		// Enough rounds to fill the shared count. The account's own count, which
		// they do fill, is emptied on the way: it blocks nobody else.
		for range loginAttemptsPerAccount/(loginAttemptsPerIP-1) + 1 {
			w.miss(t, ownEmail, limitAddress, loginAttemptsPerIP-1)
			require.NoError(t, w.login(ownEmail, emailChangePassword, limitAddress))
			// Only the round before the first proof counts, and no attempt that
			// was not counted is given back.
			require.Equal(t, loginAttemptsPerIP-1, w.attemptsOf(t, sharedKey))
			require.Equal(t, loginAttemptsPerIP-1, w.attemptsOf(t, sharedIPKey))

			owner, err := w.db.GetUserByEmail(w.ctx, ownEmail)
			require.NoError(t, err)
			w.svc.deleteLoginBudget(w.ctx, loginAttemptKeyPrefix+owner.UID)
		}

		require.NoError(t, w.login(limitEmail, emailChangePassword, "192.0.2.11"))
	})

	t.Run("letting each proof end", func(t *testing.T) {
		t.Parallel()

		w, proof := setup(t)
		w.miss(t, ownEmail, limitAddress, loginAttemptsPerIP-1)
		require.NoError(t, w.login(ownEmail, emailChangePassword, limitAddress))
		w.svc.deleteLoginBudget(w.ctx, proof)
		w.miss(t, ownEmail, limitAddress, 1)

		// Without a proof the address has its 10 attempts, like a stranger.
		requireLimited(t, w.login(ownEmail, emailChangePassword, limitAddress), loginAttemptIPWindow)
		require.Equal(t, loginAttemptsPerIP, w.attemptsOf(t, sharedKey))
		require.NoError(t, w.login(limitEmail, emailChangePassword, "192.0.2.11"))
	})
}

// TestLoginDirectoryPasswordRefillsTheAddress: a person known to the directory
// only starts over after a right password, like everybody else.
func TestLoginDirectoryPasswordRefillsTheAddress(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	_, svc, _, ctx := usernameLDAPLogin(t, "(uid=%s)")
	login := func(password string) error {
		_, err := svc.Login(ctx, "", "alice", password, Context{ClientIP: limitAddress})

		return err
	}

	for range loginAttemptsPerIP - 1 {
		r.ErrorIs(login("wrong"), ErrInvalidCredentials)
	}

	r.NoError(login("directory-password"))

	for range loginAttemptsPerIP {
		r.ErrorIs(login("wrong"), ErrInvalidCredentials)
	}

	requireLimited(t, login("directory-password"), loginAttemptIPWindow)
}

// TestPasswordResetOpensEverySpellingBlock: attempts under a spelling that names
// no account also block the account, and the reset must still let it in.
func TestPasswordResetOpensEverySpellingBlock(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newLimitWorld(t)

	for _, identifier := range []string{limitEmail, "alice"} {
		for i := range loginAttemptsPerAccount {
			w.miss(t, limitSpellings(identifier)[3], fmt.Sprintf("192.0.2.%d", i/loginAttemptsPerIP), 1)
		}

		requireLimited(t, w.login(identifier, emailChangePassword, "198.51.100.1"), loginAttemptWindow)
	}

	reset, err := w.svc.OperatorResetPassword(w.ctx, limitEmail)
	r.NoError(err)

	for _, identifier := range []string{limitEmail, "alice"} {
		for _, address := range []string{"192.0.2.0", "198.51.100.1", ""} {
			r.NoError(w.login(identifier, reset.Password, address), "%s from %q", identifier, address)
		}
	}
}

func TestPasswordResetClearsTheLoginLimits(t *testing.T) {
	t.Parallel()

	resets := map[string]func(t *testing.T, w *resetWorld) string{
		"emailed link": func(t *testing.T, w *resetWorld) string {
			t.Helper()
			require.NoError(t, w.reset(w.requestLink(t)))

			return resetNewPassword
		},
		"operator command": func(t *testing.T, w *resetWorld) string {
			t.Helper()
			reset, err := w.svc.OperatorResetPassword(w.ctx, resetEmail)
			require.NoError(t, err)

			return reset.Password
		},
	}

	for name, reset := range resets {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			w := newResetWorld(t)
			skipWrongPasswordHashes(w.svc)

			login := func(password, clientIP string) error {
				_, err := w.svc.Login(w.ctx, "", resetEmail, password, Context{ClientIP: clientIP})

				return err
			}

			for i := range loginAttemptsPerAccount {
				r.ErrorIs(login("wrong", fmt.Sprintf("192.0.2.%d", i/loginAttemptsPerIP)), ErrInvalidCredentials)
			}

			requireLimited(t, login(resetOldPassword, "198.51.100.1"), loginAttemptWindow)
			requireLimited(t, login(resetOldPassword, "192.0.2.0"), loginAttemptIPWindow)

			password := reset(t, w)
			r.NoError(login(password, "192.0.2.0"))
			r.NoError(login(password, "198.51.100.1"))

			counters, err := w.db.ListStateEntries(w.ctx, nil, loginAttemptIPKeyPrefix+w.user.UID)
			r.NoError(err)
			r.Empty(counters, "every address starts over")
		})
	}
}

// TestLoginLimitIsAuditedOnce: one event when a budget runs out, next to the
// one of the wrong passwords.
func TestLoginLimitIsAuditedOnce(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	w := newLimitWorld(t)
	reasons := func() map[any]int {
		got := map[any]int{}
		for _, event := range listOrgEvents(t, w.ctx, w.db, w.org.UID, models.EventTypeAuthLoginFailed) {
			got[event.Payload["reason"]]++
			r.Equal("alice-audit", event.Payload["email"])
		}

		return got
	}

	setUsernameRow(t, w.ctx, w.db, w.user.UID, "alice-audit")
	w.miss(t, "alice-audit", limitAddress, loginAttemptsPerIP)
	r.Equal(map[any]int{auditReasonInvalidCredentials: 1}, reasons())

	for range 3 {
		r.ErrorIs(w.login("alice-audit", "wrong-password", limitAddress), ErrRateLimited)
	}

	r.Equal(map[any]int{auditReasonInvalidCredentials: 1, auditReasonTooManyAttempts: 1}, reasons())

	for _, event := range listOrgEvents(t, w.ctx, w.db, w.org.UID, models.EventTypeAuthLoginFailed) {
		if event.Payload["reason"] == auditReasonTooManyAttempts {
			r.InDelta(1, event.Payload["count"], 0, "the refusals after it are not counted")
		}
	}
}

// TestLoginLimitWhenTheStoreFails: an attempt that cannot be counted is not
// checked. One that cannot be given back still signs in.
func TestLoginLimitWhenTheStoreFails(t *testing.T) {
	t.Parallel()

	newFaulty := func(t *testing.T) (*limitWorld, *queryFault) {
		t.Helper()
		w := newLimitWorld(t)

		return w, installQueryFault(w.db)
	}

	t.Run("count", func(t *testing.T) {
		t.Parallel()
		w, fault := newFaulty(t)
		fault.during(t, failingSQL(`"state_entries"`, loginAttemptIPKeyPrefix), func() {
			err := w.login(limitEmail, emailChangePassword, limitAddress)
			require.ErrorContains(t, err, "failed to count a sign-in attempt")
		})
		require.NoError(t, w.login(limitEmail, emailChangePassword, limitAddress))
	})

	for name, tt := range map[string]struct {
		fault sqlFault
		want  string
	}{
		"end of the block":    {failingSQL(`FROM "state_entries"`, loginAttemptIPKeyPrefix).after(1), "failed to read"},
		"proof":               {failingSQL(`FROM "state_entries"`, loginProofKeyPrefix), "failed to read a sign-in proof"},
		"record of the block": {failingSQL(`"state_entries"`, loginLimitNoticeKeyPrefix), "failed to record"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, fault := newFaulty(t)
			w.miss(t, limitEmail, limitAddress, loginAttemptsPerIP)
			fault.during(t, tt.fault, func() {
				require.ErrorContains(t, w.login(limitEmail, emailChangePassword, limitAddress), tt.want)
			})
			requireLimited(t, w.login(limitEmail, emailChangePassword, limitAddress), loginAttemptIPWindow)
		})
	}

	t.Run("give back", func(t *testing.T) {
		t.Parallel()
		w, fault := newFaulty(t)
		accountKey := loginAttemptKeyPrefix + w.user.UID
		before := w.attemptsOf(t, accountKey)
		// The second read of the account's counter is the one of the return.
		fault.during(t, failingSQL(`FROM "state_entries"`, accountKey).after(1), func() {
			require.NoError(t, w.login(limitEmail, emailChangePassword, limitAddress))
		})
		require.Equal(t, before+1, w.attemptsOf(t, accountKey))
	})

	t.Run("refill", func(t *testing.T) {
		t.Parallel()
		w, fault := newFaulty(t)
		fault.during(t, failingSQL(`UPDATE "state_entries"`, "SET deleted_at", loginAttemptIPKeyPrefix), func() {
			require.NoError(t, w.login(limitEmail, emailChangePassword, limitAddress))
		})
	})

	t.Run("record of a right password", func(t *testing.T) {
		t.Parallel()
		w, fault := newFaulty(t)
		fault.during(t, failingSQL(`INSERT INTO "state_entries"`, loginProofKeyPrefix), func() {
			require.NoError(t, w.login(limitEmail, emailChangePassword, limitAddress))
		})
	})

	t.Run("password reset", func(t *testing.T) {
		t.Parallel()
		w := newResetWorld(t)
		token := w.requestLink(t)
		w.fault.during(t, failingSQL(`FROM "state_entries"`, loginAttemptIPKeyPrefix), func() {
			require.NoError(t, w.reset(token))
		})
	})
}

// reopenedStore answers that a budget has no end: it reopened between the
// refusal and the read.
type reopenedStore struct{ db.Service }

func (reopenedStore) BumpGlobalCounterInWindow(context.Context, string, int, time.Duration) (bool, error) {
	return true, nil
}

func TestLoginLimitThatJustReopened(t *testing.T) {
	t.Parallel()

	w := newLimitWorld(t)
	w.svc.db = reopenedStore{w.db}

	var limited *LoginLimitedError

	require.ErrorAs(t, w.login(limitEmail, emailChangePassword, limitAddress), &limited)
	require.Equal(t, time.Second, limited.RetryAfter)
}

func TestFoldLoginIdentifier(t *testing.T) {
	t.Parallel()

	for _, variant := range []string{
		"jose smith", " JOSE   Smith ", "Jos\u00e9 Smith", "Jose\u0301 smith", "jo\u200bse smith", "\uff4aose smith",
	} {
		require.Equal(t, "jose smith", foldLoginIdentifier(variant), "%q", variant)
	}

	require.NotEqual(t, foldLoginIdentifier("alice"), foldLoginIdentifier("alice2"))
	require.Len(t, loginBudgetAccount(strings.Repeat("a", 100_000), nil), 64, "the key stays short")
}
