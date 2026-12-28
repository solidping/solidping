package checks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

// BulkUpdateSkipUnchanged is a check already in the wanted state.
const BulkUpdateSkipUnchanged = "unchanged"

// parseBulkIntegrations reads `changes.integrations` and checks what can be
// checked without the database. The returned lists have no duplicate.
func parseBulkIntegrations(raw json.RawMessage) (*BulkIntegrationChanges, error) {
	var changes BulkIntegrationChanges

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&changes); err != nil {
		return nil, fmt.Errorf("%w: integrations: %w", errBulkInvalidChanges, err)
	}

	// Capped as sent, duplicates included, like checkUids.
	switch total := len(changes.Add) + len(changes.Remove); {
	case total == 0:
		return nil, errBulkNoIntegrations
	case total > MaxBulkIntegrations:
		return nil, errBulkTooManyIntegrations
	}

	changes.Add = sortedUnique(changes.Add)
	changes.Remove = sortedUnique(changes.Remove)

	for _, uid := range changes.Add {
		if slices.Contains(changes.Remove, uid) {
			return nil, fmt.Errorf("%w: %q", errBulkIntegrationBoth, uid)
		}
	}

	return &changes, nil
}

func sortedUnique(uids []string) []string {
	out := slices.Clone(uids)
	slices.Sort(out)

	return slices.Compact(out)
}

// validateBulkIntegrations loads the integrations of the org once for the
// whole batch. An unknown, deleted or foreign UID gets the same answer. Only
// an added integration has to be able to notify: removing one that cannot is
// how an old binding is cleaned up.
func (s *Service) validateBulkIntegrations(
	ctx context.Context, orgUID string, changes *BulkIntegrationChanges,
) error {
	rows, err := s.db.ListChannels(ctx, &models.ListIntegrationsFilter{OrganizationUID: orgUID})
	if err != nil {
		return fmt.Errorf("list integrations: %w", err)
	}

	types := make(map[string]models.ConnectionType, len(rows))
	for _, row := range rows {
		types[row.UID] = row.Type
	}

	for _, uid := range slices.Concat(changes.Add, changes.Remove) {
		if _, ok := types[uid]; !ok {
			return fmt.Errorf("%w: %q", errBulkUnknownIntegration, uid)
		}
	}

	for _, uid := range changes.Add {
		if !models.CapabilitiesFor(types[uid]).CanNotify {
			return fmt.Errorf("%w: %q", errBulkCannotNotify, uid)
		}
	}

	return nil
}

// prepareBulkIntegrations validates the integration changes, reads the current
// bindings in one query and returns what to run on each check. It does not go
// through prepareCheckUpdate: a check whose stored config would no longer
// validate still gets its integration, and check versions do not cover
// bindings.
func (s *Service) prepareBulkIntegrations(
	ctx context.Context, orgUID string, raw json.RawMessage, dryRun bool,
) (bulkApply, error) {
	changes, err := parseBulkIntegrations(raw)
	if err != nil {
		return nil, err
	}

	if validationErr := s.validateBulkIntegrations(ctx, orgUID, changes); validationErr != nil {
		return nil, validationErr
	}

	links, err := s.db.ListCheckChannelLinks(ctx, orgUID)
	if err != nil {
		return nil, fmt.Errorf("list check integrations: %w", err)
	}

	bound := make(map[string]map[string]bool)

	for _, link := range links {
		if bound[link.CheckUID] == nil {
			bound[link.CheckUID] = make(map[string]bool)
		}

		bound[link.CheckUID][link.ConnectionUID] = true
	}

	return func(ctx context.Context, check *models.Check) (*BulkUpdateSkip, []base.ValidationErrorField) {
		return s.bulkBindOne(ctx, check, changes, bound[check.UID], dryRun), nil
	}, nil
}

// bulkBindOne adds and removes the bindings one check needs. A nil skip means
// the check is updated.
func (s *Service) bulkBindOne(
	ctx context.Context, check *models.Check, changes *BulkIntegrationChanges, bound map[string]bool, dryRun bool,
) *BulkUpdateSkip {
	skip := &BulkUpdateSkip{UID: check.UID, Slug: check.Slug}

	if assertDemoMayWriteCheck(ctx, check) != nil {
		skip.Reason = BulkUpdateSkipReadOnly

		return skip
	}

	add := slices.DeleteFunc(slices.Clone(changes.Add), func(uid string) bool { return bound[uid] })
	remove := slices.DeleteFunc(slices.Clone(changes.Remove), func(uid string) bool { return !bound[uid] })

	if len(add) == 0 && len(remove) == 0 {
		skip.Reason = BulkUpdateSkipUnchanged

		return skip
	}

	if dryRun {
		return nil
	}

	if err := s.db.ChangeCheckConnections(ctx, check, add, remove); err != nil {
		slog.ErrorContext(ctx, "bulk update of a check's integrations failed",
			"check_uid", check.UID, "cause", bulkFaultCause(err))

		skip.Reason, skip.Message = BulkUpdateSkipError, errBulkInternal.Error()

		return skip
	}

	return nil
}
