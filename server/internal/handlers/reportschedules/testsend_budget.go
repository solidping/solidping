package reportschedules

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Budgets of test sends (spec 2027-01-02-08). The recipient of a test is free,
// and every organization shares the reputation of the sending domain.
const (
	testSendWindow = time.Hour

	// testSendOrgKeyPrefix keys report_test_send_org:<organization uid>.
	testSendOrgKeyPrefix = "report_test_send_org:"
	testSendsPerOrg      = 20

	// testSendAddressKeyPrefix keys report_test_send_to:<sha256(address)>, one
	// count for all organizations. An address is personal data: only its hash
	// is in the key.
	testSendAddressKeyPrefix = "report_test_send_to:"
	testSendsPerAddress      = 3
)

// TestSendLimitedError refuses a test send over one of its budgets.
type TestSendLimitedError struct {
	// RetryAfter is how long until the budget opens again.
	RetryAfter time.Duration
	// PerAddress is true for the budget of the address, false for the one of
	// the organization.
	PerAddress bool
}

// Error implements error. It does not hold the address.
func (e *TestSendLimitedError) Error() string {
	if e.PerAddress {
		return "too many test reports to this address"
	}

	return "too many test reports in this organization"
}

// takeTestSend counts a test on the budget of the organization, and on the one
// of the address unless it is the caller's own. It returns the keys it counted
// on, or a *TestSendLimitedError and nothing counted.
func (s *Service) takeTestSend(ctx context.Context, orgUID, address, callerEmail string) ([]string, error) {
	orgKey := testSendOrgKeyPrefix + orgUID

	// The organization first: once its budget is empty, it cannot hold the
	// count of an address that other organizations share.
	if err := s.spendTestSend(ctx, orgKey, testSendsPerOrg, false); err != nil {
		return nil, err
	}

	spent := []string{orgKey}

	address = strings.ToLower(address)
	if address == strings.ToLower(callerEmail) {
		return spent, nil
	}

	sum := sha256.Sum256([]byte(address))
	addressKey := testSendAddressKeyPrefix + hex.EncodeToString(sum[:])

	if err := s.spendTestSend(ctx, addressKey, testSendsPerAddress, true); err != nil {
		s.returnTestSend(ctx, spent)

		return nil, err
	}

	return append(spent, addressKey), nil
}

// spendTestSend counts a test on one budget, or refuses it.
func (s *Service) spendTestSend(ctx context.Context, key string, limit int, perAddress bool) error {
	limited, err := s.db.BumpGlobalCounterInWindow(ctx, key, limit, testSendWindow)
	if err != nil {
		return fmt.Errorf("count a test send: %w", err)
	}

	if !limited {
		return nil
	}

	entry, err := s.db.GetStateEntry(ctx, nil, key)
	if err != nil {
		return fmt.Errorf("read a test send budget: %w", err)
	}

	// Without an entry, the budget opened again in between.
	retryAfter := time.Second
	if entry != nil && entry.ExpiresAt != nil {
		retryAfter = max(time.Until(*entry.ExpiresAt), time.Second)
	}

	return &TestSendLimitedError{RetryAfter: retryAfter, PerAddress: perAddress}
}

// returnTestSend gives back a test that was not queued. Best effort: the cost
// of a failure is one test.
func (s *Service) returnTestSend(ctx context.Context, keys []string) {
	// The client may be gone: its test was still not sent.
	ctx = context.WithoutCancel(ctx)

	for _, key := range keys {
		if err := s.db.ReturnGlobalCounter(ctx, key); err != nil {
			slog.WarnContext(ctx, "Failed to give back a report test send", "error", err)
		}
	}
}
