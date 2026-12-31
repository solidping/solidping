package scim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
)

// ListUsers returns the users that match the filter.
func (s *Service) ListUsers(ctx context.Context, org *models.Organization, query ListQuery) (*ListResponse, error) {
	terms, err := parseFilter(query.Filter)
	if err != nil {
		return nil, err
	}

	err = checkFilter(terms, attrID, attrUserName, attrExternalID, attrEmails, attrDisplayName, attrActive)
	if err != nil {
		return nil, err
	}

	records, err := s.db.ListSCIMUsers(ctx, org.UID, db.SCIMUserFilter{
		UserName: terms[attrUserName], ExternalID: terms[attrExternalID],
	})
	if err != nil {
		return nil, err
	}

	matching := make([]*models.SCIMUser, 0, len(records))

	for _, record := range records {
		if userMatches(record, terms) {
			matching = append(matching, record)
		}
	}

	return page(matching, query, func(record *models.SCIMUser) any { return s.userResource(org, record) }), nil
}

func userMatches(record *models.SCIMUser, terms map[string]string) bool {
	for name, value := range terms {
		matches := true

		switch name {
		case attrID:
			matches = record.UID == value
		case attrUserName:
			matches = strings.EqualFold(record.UserName, value)
		case attrExternalID:
			matches = deref(record.ExternalID) == value
		case attrEmails:
			matches = strings.EqualFold(emailOf(record), value)
		case attrDisplayName:
			matches = strings.EqualFold(record.Attributes.DisplayName, value)
		case attrActive:
			matches = strconv.FormatBool(record.Active) == strings.ToLower(value)
		}

		if !matches {
			return false
		}
	}

	return true
}

// GetUser returns one user.
func (s *Service) GetUser(ctx context.Context, org *models.Organization, uid string) (*UserResource, error) {
	record, err := s.record(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	return s.userResource(org, record), nil
}

// CreateUser gives a person access to the organization, creating their account
// when they have none.
func (s *Service) CreateUser(
	ctx context.Context, org *models.Organization, body map[string]any,
) (*UserResource, error) {
	fields, err := parseUser(body)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	if err = s.checkUserName(ctx, org.UID, fields.UserName, ""); err != nil {
		return nil, err
	}

	user, err := s.account(ctx, org, fields)
	if err != nil {
		return nil, err
	}

	record, err := s.db.GetSCIMUserByAccount(ctx, org.UID, user.UID)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		record = models.NewSCIMUser(org.UID, user.UID, fields.UserName)
	case err != nil:
		return nil, err
	case record.DeletedAt == nil:
		return nil, conflict("%s already belongs to the user %s", user.Email, record.UserName)
	default:
		// Deleted before, created again: the same person comes back.
		record.CreatedAt = time.Now()
	}

	record.DeletedAt = nil
	record.Active = fields.Active
	fields.copyTo(record)

	// The access comes first: when it is refused (no seat left), no record is
	// kept, so the identity provider can send the same creation again.
	if fields.Active {
		err = s.giveAccess(ctx, org, user)
	} else {
		err = s.checkRemovable(ctx, org, record)
	}

	if err != nil {
		return nil, err
	}

	if err = s.db.SaveSCIMUser(ctx, record); err != nil {
		return nil, err
	}

	// A member the identity provider creates as inactive loses their access.
	if !fields.Active {
		if err = s.takeAccess(ctx, org, record); err != nil {
			return nil, err
		}
	}

	return s.userResource(org, record), nil
}

// account returns the account of the person, creating it when there is none.
func (s *Service) account(ctx context.Context, org *models.Organization, fields *userFields) (*models.User, error) {
	address := fields.email()

	user, err := s.accounts.ProvisionAccount(ctx, org.UID, address, displayName(&fields.Attributes))

	if managed, ok := errors.AsType[*auth.ManagedError](err); ok {
		return nil, refused("The accounts of %s are created by the identity provider of the organization that manages "+
			"this domain", managed.Domain)
	}

	switch {
	case errors.Is(err, auth.ErrInvalidEmail):
		return nil, badRequest(scimTypeInvalidValue,
			"%q is not an email address: send one in emails, or as the userName", address)
	case errors.Is(err, auth.ErrEmailNotVerified):
		return nil, conflict("The SolidPing account of %s has not verified this address: "+
			"they must do it before they can be linked", address)
	case errors.Is(err, auth.ErrOutsideDomains):
		return nil, refused("%s is outside the verified domains of the organization: "+
			"verify this domain in SolidPing, or invite the person first", address)
	case errors.Is(err, auth.ErrServiceAccount):
		return nil, conflict("%s is not the account of a person", address)
	default:
		return user, err
	}
}

// ReplaceUser writes every attribute of a user.
func (s *Service) ReplaceUser(
	ctx context.Context, org *models.Organization, uid string, body map[string]any,
) (*UserResource, error) {
	fields, err := parseUser(body)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	record, err := s.record(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	return s.saveUser(ctx, org, record, fields)
}

// PatchUser changes some attributes of a user.
func (s *Service) PatchUser(
	ctx context.Context, org *models.Organization, uid string, patch *PatchRequest,
) (*UserResource, error) {
	defer s.lock(org.UID)()

	record, err := s.record(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	fields := &userFields{
		UserName:   record.UserName,
		ExternalID: deref(record.ExternalID),
		Active:     record.Active,
		Attributes: record.Attributes,
	}

	if err = fields.apply(patch.Operations); err != nil {
		return nil, err
	}

	return s.saveUser(ctx, org, record, fields)
}

func (s *Service) saveUser(
	ctx context.Context, org *models.Organization, record *models.SCIMUser, fields *userFields,
) (*UserResource, error) {
	if err := s.checkUserName(ctx, org.UID, fields.UserName, record.UID); err != nil {
		return nil, err
	}

	if !fields.Active {
		if err := s.checkRemovable(ctx, org, record); err != nil {
			return nil, err
		}
	}

	fields.copyTo(record)

	// Access is given before the record says so, and taken after. Whatever
	// fails in between, the identity provider got an error and sends the change
	// again, and nobody it deactivated can come back meanwhile.
	if fields.Active {
		if err := s.linkAccount(ctx, org, record, fields); err != nil {
			return nil, err
		}
	}

	record.Active = fields.Active

	if err := s.db.SaveSCIMUser(ctx, record); err != nil {
		return nil, err
	}

	if !fields.Active {
		if err := s.takeAccess(ctx, org, record); err != nil {
			return nil, err
		}
	}

	return s.userResource(org, record), nil
}

// linkAccount gives access to the account of the record, or to a new account
// when the person deleted theirs.
func (s *Service) linkAccount(
	ctx context.Context, org *models.Organization, record *models.SCIMUser, fields *userFields,
) error {
	user, err := s.db.GetUser(ctx, record.UserUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get the account: %w", err)
	}

	if err != nil || user == nil || user.DeletedAt != nil {
		if user, err = s.account(ctx, org, fields); err != nil {
			return err
		}

		other, otherErr := s.db.GetSCIMUserByAccount(ctx, org.UID, user.UID)
		if otherErr == nil && other.UID != record.UID {
			return conflict("%s already belongs to the user %s", user.Email, other.UserName)
		}

		if otherErr != nil && !errors.Is(otherErr, sql.ErrNoRows) {
			return otherErr
		}

		record.UserUID = user.UID
	}

	return s.giveAccess(ctx, org, user)
}

// DeleteUser takes the person's access away for good.
func (s *Service) DeleteUser(ctx context.Context, org *models.Organization, uid string) error {
	defer s.lock(org.UID)()

	record, err := s.record(ctx, org.UID, uid)
	if err != nil {
		return err
	}

	if err = s.checkRemovable(ctx, org, record); err != nil {
		return err
	}

	// Two writes: the record only disappears from the API once the access is
	// gone, so the identity provider can retry a removal that failed half-way.
	record.Active = false

	if err = s.db.SaveSCIMUser(ctx, record); err != nil {
		return err
	}

	if err = s.takeAccess(ctx, org, record); err != nil {
		return err
	}

	now := time.Now()
	record.DeletedAt = &now

	return s.db.SaveSCIMUser(ctx, record)
}

func (s *Service) record(ctx context.Context, orgUID, uid string) (*models.SCIMUser, error) {
	record, err := s.db.GetSCIMUser(ctx, orgUID, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(resourceUser, uid)
	}

	return record, err
}

// checkUserName refuses a userName another user has.
func (s *Service) checkUserName(ctx context.Context, orgUID, userName, ownUID string) error {
	records, err := s.db.ListSCIMUsers(ctx, orgUID, db.SCIMUserFilter{UserName: userName})
	if err != nil {
		return err
	}

	for _, record := range records {
		if record.UID != ownUID {
			return conflict("The userName %s is already used", userName)
		}
	}

	return nil
}

func (f *userFields) copyTo(record *models.SCIMUser) {
	record.UserName = f.UserName
	record.ExternalID = nil
	record.Attributes = f.Attributes

	if f.ExternalID != "" {
		externalID := f.ExternalID
		record.ExternalID = &externalID
	}
}

func emailOf(record *models.SCIMUser) string {
	if record.Attributes.Email != "" {
		return record.Attributes.Email
	}

	if strings.Contains(record.UserName, "@") {
		return record.UserName
	}

	return ""
}

func (s *Service) userResource(org *models.Organization, record *models.SCIMUser) *UserResource {
	resource := &UserResource{
		Schemas:     []string{schemaUser},
		ID:          record.UID,
		ExternalID:  deref(record.ExternalID),
		UserName:    record.UserName,
		DisplayName: record.Attributes.DisplayName,
		Emails:      []emailResource{},
		Active:      record.Active,
		Meta: meta{
			ResourceType: resourceUser,
			Created:      record.CreatedAt.UTC(),
			LastModified: record.UpdatedAt.UTC(),
			Location:     s.baseURL(org) + "/Users/" + record.UID,
		},
	}

	name := nameResource{
		Formatted:  record.Attributes.Formatted,
		GivenName:  record.Attributes.GivenName,
		FamilyName: record.Attributes.FamilyName,
	}
	if name != (nameResource{}) {
		resource.Name = &name
	}

	if email := emailOf(record); email != "" {
		resource.Emails = append(resource.Emails, emailResource{Value: email, Type: "work", Primary: true})
	}

	return resource
}

func deref(value *string) string {
	if value == nil {
		return ""
	}

	return *value
}
