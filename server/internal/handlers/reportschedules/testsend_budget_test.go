package reportschedules

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/httpx"
)

const (
	budgetCaller  = "caller@acme.example"
	budgetOutside = "outside@acme.example"
)

// send asks for one test from budgetCaller.
func (e *testSendEnv) send(t *testing.T, uid, address string) error {
	t.Helper()

	_, err := e.svc.TestSend(t.Context(), e.org.Slug, uid,
		TestSendInput{Address: address, CallerEmail: budgetCaller}, time.Now())

	return err
}

func requireLimited(t *testing.T, err error, perAddress bool) {
	t.Helper()

	var limited *TestSendLimitedError

	require.ErrorAs(t, err, &limited)
	require.Equal(t, perAddress, limited.PerAddress)
	require.Greater(t, limited.RetryAfter, 59*time.Minute)
	require.LessOrEqual(t, limited.RetryAfter, time.Hour)
	require.NotContains(t, err.Error(), "@")
}

func TestTestSendBudget_OutsideAddress(t *testing.T) {
	t.Parallel()

	env := setupTestSendEnv(t)
	schedule := env.createSchedule(t)

	// Every spelling of one mailbox uses one budget.
	for _, address := range []string{budgetOutside, "OUTSIDE@Acme.Example", "Bob <" + budgetOutside + ">"} {
		require.NoError(t, env.send(t, schedule.UID, address))
	}

	for _, address := range []string{budgetOutside, "Outside@acme.example", `"Al" <` + budgetOutside + `>`} {
		requireLimited(t, env.send(t, schedule.UID, address), true)
	}

	require.Len(t, env.enqueuer.queued(), testSendsPerAddress)

	// The refused tests used nothing of the organization.
	for i := range testSendsPerOrg - testSendsPerAddress {
		require.NoError(t, env.send(t, schedule.UID, fmt.Sprintf("other-%d@acme.example", i)))
	}

	// The address is not in a key.
	entries, err := env.svc.db.ListStateEntries(t.Context(), nil, "report_test_send")
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	for _, entry := range entries {
		require.NotContains(t, strings.ToLower(entry.Key), "acme")
	}
}

func TestTestSendBudget_AddressIsSharedByOrganizations(t *testing.T) {
	t.Parallel()

	env := setupTestSendEnv(t)
	schedule := env.createSchedule(t)
	other := env.otherOrg(t)
	otherSchedule := other.createSchedule(t)

	require.NoError(t, env.send(t, schedule.UID, budgetOutside))
	require.NoError(t, env.send(t, schedule.UID, budgetOutside))
	require.NoError(t, other.send(t, otherSchedule.UID, budgetOutside))
	requireLimited(t, other.send(t, otherSchedule.UID, budgetOutside), true)
}

// otherOrg is a second organization on the same database.
func (e *testSendEnv) otherOrg(t *testing.T) *testSendEnv {
	t.Helper()

	org := models.NewOrganization("other-send-org", "Other Send Org")
	require.NoError(t, e.svc.db.CreateOrganization(t.Context(), org))

	return &testSendEnv{svc: e.svc, enqueuer: e.enqueuer, org: org}
}

func TestTestSendBudget_Organization(t *testing.T) {
	t.Parallel()

	env := setupTestSendEnv(t)
	schedule := env.createSchedule(t)

	for i := range testSendsPerOrg {
		require.NoError(t, env.send(t, schedule.UID, fmt.Sprintf("many-%d@acme.example", i)))
	}

	requireLimited(t, env.send(t, schedule.UID, budgetOutside), false)
	requireLimited(t, env.send(t, schedule.UID, budgetCaller), false)
	require.Len(t, env.enqueuer.queued(), testSendsPerOrg)

	// Another organization can still send, and the refused test used nothing of
	// the address.
	other := env.otherOrg(t)
	otherSchedule := other.createSchedule(t)

	for range testSendsPerAddress {
		require.NoError(t, other.send(t, otherSchedule.UID, budgetOutside))
	}
}

func TestTestSendBudget_CallerAddress(t *testing.T) {
	t.Parallel()

	env := setupTestSendEnv(t)
	schedule := env.createSchedule(t)

	for range testSendsPerOrg {
		require.NoError(t, env.send(t, schedule.UID, "Caller@acme.example"))
	}

	requireLimited(t, env.send(t, schedule.UID, budgetCaller), false)
}

// TestTestSendBudget_RefusedUsesNone: only a queued test uses a budget.
func TestTestSendBudget_RefusedUsesNone(t *testing.T) {
	t.Parallel()

	env := setupTestSendEnv(t)
	schedule := env.createSchedule(t)

	const unsubscribed = "unsubscribed@acme.example"

	require.NoError(t, env.svc.db.CreateEmailSuppression(t.Context(),
		models.NewEmailSuppression(env.org.UID, unsubscribed, nil, models.EmailSuppressionSourceLink)))

	broken := &testSendEnv{svc: NewService(env.svc.db, &config.Config{}, failingEnqueuer{}), org: env.org}

	for range testSendsPerOrg + 1 {
		require.ErrorIs(t, env.send(t, schedule.UID, "not an address"), ErrInvalidRecipient)
		require.ErrorIs(t, env.send(t, schedule.UID, unsubscribed), ErrRecipientSuppressed)
		require.ErrorIs(t, env.send(t, schedule.UID, "Bob <"+unsubscribed+">"), ErrRecipientSuppressed)
		require.ErrorIs(t, env.send(t, "nope", budgetOutside), ErrReportScheduleNotFound)
		require.ErrorIs(t, broken.send(t, schedule.UID, budgetOutside), errDBDown)
	}

	require.Empty(t, env.enqueuer.queued())

	for range testSendsPerAddress {
		require.NoError(t, env.send(t, schedule.UID, budgetOutside))
	}
}

func TestBareAddress(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]string{
		" x@acme.example ":                  "x@acme.example",
		"Bob <x@acme.example>":              "x@acme.example",
		`"x"@acme.example`:                  "x@acme.example",
		`"a b"@acme.example`:                `"a b"@acme.example`,
		`"v@acme.example, x"@other.example`: `"v@acme.example, x"@other.example`,
	} {
		got, err := bareAddress(value)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

// budgetDB replaces the answers of the counters.
type budgetDB struct {
	db.Service

	bumpErr, readErr, returnErr error
	full                        bool
}

func (b *budgetDB) BumpGlobalCounterInWindow(context.Context, string, int, time.Duration) (bool, error) {
	return b.full, b.bumpErr
}

func (b *budgetDB) GetStateEntry(context.Context, *string, string) (*models.StateEntry, error) {
	return nil, b.readErr
}

func (b *budgetDB) ReturnGlobalCounter(context.Context, string) error { return b.returnErr }

func TestTestSendBudget_Database(t *testing.T) {
	t.Parallel()

	env := setupTestSendEnv(t)
	schedule := env.createSchedule(t)

	send := func(counters *budgetDB, enqueuer TestSendEnqueuer) error {
		counters.Service = env.svc.db
		broken := &testSendEnv{svc: NewService(counters, &config.Config{}, enqueuer), org: env.org}

		return broken.send(t, schedule.UID, budgetOutside)
	}

	// A test that cannot be counted is not sent.
	require.ErrorIs(t, send(&budgetDB{bumpErr: errDBDown}, env.enqueuer), errDBDown)
	require.ErrorIs(t, send(&budgetDB{full: true, readErr: errDBDown}, env.enqueuer), errDBDown)

	// The budget opened again between the count and the read.
	var limited *TestSendLimitedError

	require.ErrorAs(t, send(&budgetDB{full: true}, env.enqueuer), &limited)
	require.Equal(t, time.Second, limited.RetryAfter)
	require.Empty(t, env.enqueuer.queued())

	// A test that cannot be given back still answers the first error.
	require.ErrorIs(t, send(&budgetDB{returnErr: errors.ErrUnsupported}, failingEnqueuer{}), errDBDown)
}

func TestTestSendHandler_Limited(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		err        *TestSendLimitedError
		wantHeader int
		wantTitle  string
	}{
		{
			"address", &TestSendLimitedError{RetryAfter: 59*time.Minute + 100*time.Millisecond, PerAddress: true},
			3541, "Too many test reports to this address. Try again in 60 minutes.",
		},
		{
			"organization", &TestSendLimitedError{RetryAfter: time.Second},
			1, "Too many test reports in this organization. Try again in 1 minute.",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			handler := NewHandler(nil, &config.Config{})
			router := httpx.New()
			router.POST("/test", func(writer http.ResponseWriter, req *http.Request) error {
				return handler.handleError(writer, req, testCase.err)
			})

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/test", nil))

			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			require.Equal(t, strconv.Itoa(testCase.wantHeader), rec.Header().Get("Retry-After"))
			require.Contains(t, rec.Body.String(), testCase.wantTitle)
			require.Contains(t, rec.Body.String(), `"RATE_LIMITED"`)
		})
	}
}
