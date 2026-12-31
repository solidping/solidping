package scim

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/teams"
)

// directory maps the SCIM users of an organization to their accounts and back.
type directory struct {
	byID      map[string]*models.SCIMUser
	byAccount map[string]*models.SCIMUser
}

func (s *Service) directory(ctx context.Context, orgUID string) (*directory, error) {
	records, err := s.db.ListSCIMUsers(ctx, orgUID, db.SCIMUserFilter{})
	if err != nil {
		return nil, err
	}

	dir := &directory{
		byID:      make(map[string]*models.SCIMUser, len(records)),
		byAccount: make(map[string]*models.SCIMUser, len(records)),
	}

	for _, record := range records {
		dir.byID[record.UID] = record
		dir.byAccount[record.UserUID] = record
	}

	return dir, nil
}

// membersByTeam lists the SCIM users of the teams, of one team when teamUID is
// not empty.
func (s *Service) membersByTeam(
	ctx context.Context, orgUID, teamUID string, dir *directory,
) (map[string][]*models.SCIMUser, error) {
	members, err := s.db.ListTeamMembers(ctx, orgUID, teamUID)
	if err != nil {
		return nil, err
	}

	byTeam := map[string][]*models.SCIMUser{}

	for _, member := range members {
		if record := dir.byAccount[member.UserUID]; record != nil {
			byTeam[member.TeamUID] = append(byTeam[member.TeamUID], record)
		}
	}

	return byTeam, nil
}

func (s *Service) scimTeams(ctx context.Context, orgUID string) ([]*models.Team, error) {
	all, err := s.db.ListTeams(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	managed := make([]*models.Team, 0, len(all))

	for _, team := range all {
		if team.SCIMManaged {
			managed = append(managed, team)
		}
	}

	return managed, nil
}

// ListGroups returns the groups that match the filter: the teams the identity
// provider manages, never the ones made by hand.
func (s *Service) ListGroups(ctx context.Context, org *models.Organization, query ListQuery) (*ListResponse, error) {
	terms, err := parseFilter(query.Filter)
	if err != nil {
		return nil, err
	}

	if err = checkFilter(terms, attrID, attrDisplayName, attrExternalID); err != nil {
		return nil, err
	}

	managed, err := s.scimTeams(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	matching := make([]*models.Team, 0, len(managed))

	for _, team := range managed {
		if groupMatches(team, terms) {
			matching = append(matching, team)
		}
	}

	var members map[string][]*models.SCIMUser

	if !query.ExcludeMembers && len(matching) > 0 {
		dir, dirErr := s.directory(ctx, org.UID)
		if dirErr != nil {
			return nil, dirErr
		}

		if members, err = s.membersByTeam(ctx, org.UID, "", dir); err != nil {
			return nil, err
		}
	}

	return page(matching, query, func(team *models.Team) any {
		return s.groupResource(org, team, members[team.UID], !query.ExcludeMembers)
	}), nil
}

func groupMatches(team *models.Team, terms map[string]string) bool {
	for name, value := range terms {
		matches := true

		switch name {
		case attrID:
			matches = team.UID == value
		case attrDisplayName:
			matches = strings.EqualFold(team.Name, value)
		case attrExternalID:
			matches = deref(team.SCIMExternalID) == value
		}

		if !matches {
			return false
		}
	}

	return true
}

// GetGroup returns one group.
func (s *Service) GetGroup(
	ctx context.Context, org *models.Organization, uid string, excludeMembers bool,
) (*GroupResource, error) {
	team, err := s.group(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	return s.fullGroup(ctx, org, team, excludeMembers)
}

func (s *Service) fullGroup(
	ctx context.Context, org *models.Organization, team *models.Team, excludeMembers bool,
) (*GroupResource, error) {
	if excludeMembers {
		return s.groupResource(org, team, nil, false), nil
	}

	dir, err := s.directory(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	members, err := s.membersByTeam(ctx, org.UID, team.UID, dir)
	if err != nil {
		return nil, err
	}

	return s.groupResource(org, team, members[team.UID], true), nil
}

// CreateGroup creates a team managed by the identity provider.
func (s *Service) CreateGroup(
	ctx context.Context, org *models.Organization, body map[string]any,
) (*GroupResource, error) {
	fields, err := parseGroup(body)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	if err = s.checkGroupName(ctx, org.UID, fields.DisplayName, ""); err != nil {
		return nil, err
	}

	dir, err := s.directory(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if err = checkMembers(fields, dir); err != nil {
		return nil, err
	}

	slug, err := teams.NewSlug(ctx, s.db, org.UID, fields.DisplayName)
	if err != nil {
		return nil, fmt.Errorf("make the slug of the team: %w", err)
	}

	team := models.NewTeam(org.UID, fields.DisplayName, slug)
	team.SCIMManaged = true

	if fields.ExternalID != "" {
		team.SCIMExternalID = &fields.ExternalID
	}

	if err = s.db.CreateTeam(ctx, team); err != nil {
		return nil, err
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeTeamCreated, teamTarget(team),
		models.JSONMap{auditKeySource: auditSource})

	if err = s.writeMembers(ctx, org, team, fields, dir); err != nil {
		return nil, err
	}

	return s.fullGroup(ctx, org, team, false)
}

// ReplaceGroup writes the name and the members of a group.
func (s *Service) ReplaceGroup(
	ctx context.Context, org *models.Organization, uid string, body map[string]any,
) (*GroupResource, error) {
	fields, err := parseGroup(body)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	team, err := s.group(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	dir, err := s.directory(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if err = s.saveGroup(ctx, org, team, fields, dir); err != nil {
		return nil, err
	}

	if team, err = s.group(ctx, org.UID, uid); err != nil {
		return nil, err
	}

	return s.fullGroup(ctx, org, team, false)
}

// PatchGroup changes the name or some members of a group.
func (s *Service) PatchGroup(
	ctx context.Context, org *models.Organization, uid string, patch *PatchRequest,
) error {
	defer s.lock(org.UID)()

	team, err := s.group(ctx, org.UID, uid)
	if err != nil {
		return err
	}

	dir, err := s.directory(ctx, org.UID)
	if err != nil {
		return err
	}

	members, err := s.membersByTeam(ctx, org.UID, team.UID, dir)
	if err != nil {
		return err
	}

	fields := &groupFields{
		DisplayName: team.Name,
		ExternalID:  deref(team.SCIMExternalID),
		Members:     map[string]bool{},
		Removed:     map[string]bool{},
	}
	for _, record := range members[team.UID] {
		fields.Members[record.UID] = true
	}

	if err = fields.apply(patch.Operations); err != nil {
		return err
	}

	return s.saveGroup(ctx, org, team, fields, dir)
}

func (s *Service) saveGroup(
	ctx context.Context, org *models.Organization, team *models.Team, fields *groupFields, dir *directory,
) error {
	if err := checkMembers(fields, dir); err != nil {
		return err
	}

	update := models.TeamUpdate{}
	changed := []string{}

	if fields.DisplayName != team.Name {
		if err := s.checkGroupName(ctx, org.UID, fields.DisplayName, team.UID); err != nil {
			return err
		}

		update.Name = &fields.DisplayName
		changed = append(changed, "name")
	}

	if fields.ExternalID != deref(team.SCIMExternalID) {
		update.SCIMExternalID = &fields.ExternalID
	}

	if update.Name != nil || update.SCIMExternalID != nil {
		if err := s.db.UpdateTeam(ctx, team.UID, &update); err != nil {
			return err
		}
	}

	if len(changed) > 0 {
		audit.Record(ctx, s.db, org.UID, models.EventTypeTeamUpdated, teamTarget(team),
			models.JSONMap{"changed": changed, auditKeySource: auditSource})
	}

	return s.writeMembers(ctx, org, team, fields, dir)
}

// checkMembers refuses a member that is not a user of the organization.
func checkMembers(fields *groupFields, dir *directory) error {
	for id := range fields.Members {
		if dir.byID[id] == nil {
			return badRequest(scimTypeInvalidValue, "The member %s is not a user of this organization", id)
		}
	}

	return nil
}

// writeMembers makes the team hold the asked members, and gives everybody who
// came or left the role they should now have.
func (s *Service) writeMembers(
	ctx context.Context, org *models.Organization, team *models.Team, fields *groupFields, dir *directory,
) error {
	current, err := s.membersByTeam(ctx, org.UID, team.UID, dir)
	if err != nil {
		return err
	}

	present := map[string]bool{}
	for _, record := range current[team.UID] {
		present[record.UID] = true
	}

	changed := []string{}

	for id := range fields.Members {
		if present[id] {
			continue
		}

		added, addErr := s.db.AddTeamMember(ctx, models.NewTeamMember(org.UID, team.UID, dir.byID[id].UserUID))
		if addErr != nil {
			return addErr
		}

		if added {
			changed = append(changed, dir.byID[id].UserUID)
			s.auditMember(ctx, org.UID, team, dir.byID[id].UserUID, s.accountEmail(ctx, dir.byID[id]), actionAdded)
		}
	}

	for id, record := range dir.byID {
		// An inactive user is not listed among the members, but the identity
		// provider may have put them in the team ahead of their return.
		leaves := present[id] || fields.Removed[id] || (fields.Replaced && !record.Active)
		if fields.Members[id] || !leaves {
			continue
		}

		removed, removeErr := s.db.RemoveTeamMember(ctx, team.UID, record.UserUID)
		if removeErr != nil {
			return removeErr
		}

		if removed {
			changed = append(changed, record.UserUID)
			s.auditMember(ctx, org.UID, team, record.UserUID, s.accountEmail(ctx, record), actionRemoved)
		}
	}

	return s.SyncRoles(ctx, org, changed)
}

func (s *Service) auditMember(
	ctx context.Context, orgUID string, team *models.Team, userUID, email, action string,
) {
	audit.Record(ctx, s.db, orgUID, models.EventTypeTeamMembersChanged, teamTarget(team), models.JSONMap{
		"action": action, "userUid": userUID, auditKeyEmail: email, auditKeySource: auditSource,
	})
}

// DeleteGroup deletes the team and the role it gave.
func (s *Service) DeleteGroup(ctx context.Context, org *models.Organization, uid string) error {
	defer s.lock(org.UID)()

	team, err := s.group(ctx, org.UID, uid)
	if err != nil {
		return err
	}

	members, err := s.db.ListTeamMembers(ctx, org.UID, team.UID)
	if err != nil {
		return err
	}

	if err = s.db.DeleteTeam(ctx, team.UID); err != nil {
		return err
	}

	audit.Record(ctx, s.db, org.UID, models.EventTypeTeamDeleted, teamTarget(team),
		models.JSONMap{auditKeySource: auditSource})

	userUIDs := make([]string, 0, len(members))
	for _, member := range members {
		userUIDs = append(userUIDs, member.UserUID)
	}

	return s.SyncRoles(ctx, org, userUIDs)
}

func (s *Service) group(ctx context.Context, orgUID, uid string) (*models.Team, error) {
	team, err := s.db.GetTeam(ctx, orgUID, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(resourceGroup, uid)
	}

	if err != nil {
		return nil, err
	}

	// GetTeam also takes a slug, and returns the teams made by hand.
	if !team.SCIMManaged || team.UID != uid {
		return nil, notFound(resourceGroup, uid)
	}

	return team, nil
}

func (s *Service) checkGroupName(ctx context.Context, orgUID, name, ownUID string) error {
	managed, err := s.scimTeams(ctx, orgUID)
	if err != nil {
		return err
	}

	for _, team := range managed {
		if team.UID != ownUID && strings.EqualFold(team.Name, name) {
			return conflict("The group %s already exists", name)
		}
	}

	return nil
}

func teamTarget(team *models.Team) audit.Target {
	return audit.Target{Type: "team", UID: team.UID, Name: team.Name}
}

func (s *Service) groupResource(
	org *models.Organization, team *models.Team, members []*models.SCIMUser, withMembers bool,
) *GroupResource {
	base := s.baseURL(org)
	resource := &GroupResource{
		Schemas:     []string{schemaGroup},
		ID:          team.UID,
		ExternalID:  deref(team.SCIMExternalID),
		DisplayName: team.Name,
		Meta: meta{
			ResourceType: resourceGroup,
			Created:      team.CreatedAt.UTC(),
			LastModified: team.UpdatedAt.UTC(),
			Location:     base + "/Groups/" + team.UID,
		},
	}

	if withMembers {
		list := make([]memberResource, 0, len(members))
		for _, record := range members {
			list = append(list, memberResource{
				Value: record.UID, Display: record.UserName, Ref: base + "/Users/" + record.UID,
			})
		}

		resource.Members = &list
	}

	return resource
}
