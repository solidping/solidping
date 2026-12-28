package checks

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/pkg/depgraph"
)

// Messages of the checks a bulk `dependsOn` rejects.
const (
	bulkDependsOnSelfMessage     = "a check cannot depend on itself"
	bulkDependsOnCycleMessage    = "this dependency would create a cycle"
	bulkDependsOnTemplateMessage = "a template has no dependencies"
)

// BulkDependsOn is `changes.dependsOn`: one parent added to every listed
// check. The other parents of each check are left alone, and so is a
// dependency on this parent that is already there.
type BulkDependsOn struct {
	// ParentCheckUID is the UID or the slug of the parent.
	ParentCheckUID string  `json:"parentCheckUid"`
	Kind           string  `json:"kind"`
	Description    *string `json:"description,omitempty"`
}

// parseBulkDependsOn reads `changes.dependsOn` and checks what can be checked
// without the database.
func parseBulkDependsOn(raw json.RawMessage) (*BulkDependsOn, error) {
	var change BulkDependsOn

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&change); err != nil {
		return nil, fmt.Errorf("%w: dependsOn: %w", errBulkInvalidChanges, err)
	}

	switch {
	case change.ParentCheckUID == "":
		return nil, errBulkNoParent
	case !models.CheckDependencyKind(change.Kind).IsValid():
		return nil, errBulkInvalidKind
	}

	if change.Description != nil && *change.Description == "" {
		change.Description = nil
	}

	return &change, nil
}

// bulkDependsOnState is what the whole batch is judged against. It is loaded
// once and stays right to the end: every edge the batch adds starts from the
// parent, so it could only give the parent a new ancestor through a child that
// already is one, and that child is refused.
type bulkDependsOnState struct {
	change    *BulkDependsOn
	parentUID string
	ancestors map[string]struct{}
	children  map[string]struct{}
	templates map[string]struct{}
}

// prepareBulkDependsOn validates the parent, loads the graph once and returns
// what to run on each check. As for the integrations, it does not go through
// prepareCheckUpdate: a dependency is not part of the check's own config.
func (s *Service) prepareBulkDependsOn(
	ctx context.Context, orgUID string, raw json.RawMessage, dryRun bool,
) (bulkApply, error) {
	change, err := parseBulkDependsOn(raw)
	if err != nil {
		return nil, err
	}

	templates, err := s.templateCheckUIDs(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	parent, err := s.db.GetCheckByUidOrSlug(ctx, orgUID, change.ParentCheckUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("load parent check: %w", err)
	}

	// An unknown, deleted, foreign or template parent gets the same answer.
	if err != nil || contains(templates, parent.UID) {
		return nil, fmt.Errorf("%w: %q", errBulkUnknownParent, change.ParentCheckUID)
	}

	deps, err := s.db.ListCheckDependenciesByOrg(ctx, orgUID)
	if err != nil {
		return nil, fmt.Errorf("list dependencies: %w", err)
	}

	state := &bulkDependsOnState{
		change:    change,
		parentUID: parent.UID,
		ancestors: depgraph.Ancestors(db.DependencyEdges(deps), parent.UID),
		children:  make(map[string]struct{}),
		templates: templates,
	}

	for _, dep := range deps {
		if dep.ParentCheckUID == parent.UID {
			state.children[dep.ChildCheckUID] = struct{}{}
		}
	}

	return func(ctx context.Context, check *models.Check) (*BulkUpdateSkip, []base.ValidationErrorField) {
		return s.bulkDependOne(ctx, check, state, dryRun), nil
	}, nil
}

// templateCheckUIDs lists the checks of the org that are templates.
func (s *Service) templateCheckUIDs(ctx context.Context, orgUID string) (map[string]struct{}, error) {
	var uids []string

	if err := s.db.DB().NewSelect().
		Model((*models.Check)(nil)).
		Column("uid").
		Where("organization_uid = ?", orgUID).
		Where("uid IN ("+db.TemplateCheckUIDsSQL+")").
		Scan(ctx, &uids); err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}

	templates := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		templates[uid] = struct{}{}
	}

	return templates, nil
}

func contains(set map[string]struct{}, uid string) bool {
	_, ok := set[uid]

	return ok
}

// bulkDependOne adds the parent to one check. A nil skip means the check is
// updated.
func (s *Service) bulkDependOne(
	ctx context.Context, check *models.Check, state *bulkDependsOnState, dryRun bool,
) *BulkUpdateSkip {
	skip := func(reason, code, message string) *BulkUpdateSkip {
		return &BulkUpdateSkip{UID: check.UID, Slug: check.Slug, Reason: reason, Code: code, Message: message}
	}

	switch {
	case assertDemoMayWriteCheck(ctx, check) != nil:
		return skip(BulkUpdateSkipReadOnly, "", "")
	case check.UID == state.parentUID:
		return skip(BulkUpdateSkipRejected, string(base.ErrorCodeDependencySelf), bulkDependsOnSelfMessage)
	case contains(state.ancestors, check.UID):
		return skip(BulkUpdateSkipRejected, string(base.ErrorCodeDependencyCycle), bulkDependsOnCycleMessage)
	case contains(state.templates, check.UID):
		return skip(BulkUpdateSkipRejected, "", bulkDependsOnTemplateMessage)
	case contains(state.children, check.UID):
		return skip(BulkUpdateSkipUnchanged, "", "")
	case dryRun:
		return nil
	}

	err := s.db.CreateCheckDependency(ctx, models.NewCheckDependency(
		check.OrganizationUID, state.parentUID, check.UID,
		models.CheckDependencyKind(state.change.Kind), state.change.Description))
	if err == nil {
		return nil
	}

	// A concurrent request may have added it since the graph was loaded.
	if _, findErr := s.db.FindCheckDependencyEdge(ctx, state.parentUID, check.UID); findErr == nil {
		return skip(BulkUpdateSkipUnchanged, "", "")
	}

	slog.ErrorContext(ctx, "bulk update of a check's dependencies failed",
		"check_uid", check.UID, "cause", bulkFaultCause(err))

	return skip(BulkUpdateSkipError, "", errBulkInternal.Error())
}
