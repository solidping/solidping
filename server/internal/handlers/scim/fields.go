package scim

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Attribute paths, lowercase.
const (
	attrID          = "id"
	attrUserName    = "username"
	attrExternalID  = "externalid"
	attrActive      = "active"
	attrDisplayName = "displayname"
	attrName        = "name"
	attrFormatted   = "name.formatted"
	attrGivenName   = "name.givenname"
	attrFamilyName  = "name.familyname"
	attrEmails      = "emails"
	attrMembers     = "members"

	opAdd     = "add"
	opReplace = "replace"
	opRemove  = "remove"

	keyValue = "value"

	maxValueLength = 255
)

// userFields is what a request can change on a user.
type userFields struct {
	UserName   string
	ExternalID string
	Active     bool
	Attributes models.SCIMUserAttributes
}

// emailPath matches the address of a filtered email: emails[type eq "work"].value.
var emailPath = regexp.MustCompile(`^emails\[\s*(type|primary)\s+eq\s+"?([a-z]+)"?\s*\](?:\.value)?$`)

// parseUser reads the body of a POST or a PUT. An attribute the body does not
// name is empty, and active.
func parseUser(body map[string]any) (*userFields, error) {
	fields := &userFields{Active: true}

	for path, value := range body {
		if err := fields.set(path, value); err != nil {
			return nil, err
		}
	}

	return fields, fields.validate()
}

// apply runs the operations of a PATCH on the fields.
func (f *userFields) apply(operations []PatchOperation) error {
	for i := range operations {
		operation := &operations[i]

		switch strings.ToLower(operation.Op) {
		case opAdd, opReplace:
			if err := f.write(operation); err != nil {
				return err
			}
		case opRemove:
			f.remove(normalizePath(operation.Path))
		default:
			return badRequest(scimTypeInvalidSyntax, "Unknown operation %q", operation.Op)
		}
	}

	return f.validate()
}

func (f *userFields) write(operation *PatchOperation) error {
	if operation.Path != "" {
		return f.set(operation.Path, operation.Value)
	}

	values, ok := operation.Value.(map[string]any)
	if !ok {
		return badRequest(scimTypeInvalidValue, "An operation without a path needs an object as its value")
	}

	for path, value := range values {
		if err := f.set(path, value); err != nil {
			return err
		}
	}

	return nil
}

// remove empties an attribute. userName and active cannot be empty: validate
// refuses the first, and the second keeps its value.
func (f *userFields) remove(path string) {
	if path == attrName {
		f.Attributes.Formatted, f.Attributes.GivenName, f.Attributes.FamilyName = "", "", ""

		return
	}

	if strings.HasPrefix(path, attrEmails) {
		path = attrEmails + "." + keyValue
	}

	if target := f.text(path); target != nil {
		*target = ""
	}
}

// text returns the text attribute a path names, nil for the ones SolidPing
// does not keep.
func (f *userFields) text(path string) *string {
	switch path {
	case attrUserName:
		return &f.UserName
	case attrExternalID:
		return &f.ExternalID
	case attrDisplayName:
		return &f.Attributes.DisplayName
	case attrFormatted:
		return &f.Attributes.Formatted
	case attrGivenName:
		return &f.Attributes.GivenName
	case attrFamilyName:
		return &f.Attributes.FamilyName
	case attrEmails + "." + keyValue:
		return &f.Attributes.Email
	default:
		return nil
	}
}

// set writes one attribute. The attributes SolidPing does not keep (phone
// numbers, titles, the enterprise extension) are ignored: identity providers
// send them whatever the schema says.
func (f *userFields) set(rawPath string, value any) error {
	path := normalizePath(rawPath)

	switch path {
	case attrActive:
		active, err := parseBool(value)
		if err != nil {
			return err
		}

		f.Active = active

		return nil
	case attrName:
		parts, ok := value.(map[string]any)
		if !ok {
			return badRequest(scimTypeInvalidValue, "name must be an object")
		}

		for part, partValue := range parts {
			if err := f.set(attrName+"."+part, partValue); err != nil {
				return err
			}
		}

		return nil
	case attrEmails:
		return f.setEmails(value)
	}

	if match := emailPath.FindStringSubmatch(path); match != nil {
		// Only the work or primary address is kept.
		if match[2] != "work" && match[2] != "true" {
			return nil
		}

		if object, ok := value.(map[string]any); ok {
			value = object[keyValue]
		}

		path = attrEmails + "." + keyValue
	}

	target := f.text(path)
	if target == nil {
		return nil
	}

	text, err := parseText(rawPath, value)
	if err != nil {
		return err
	}

	*target = text

	return nil
}

// setEmails keeps one address: the primary one, else the work one, else the first.
func (f *userFields) setEmails(value any) error {
	list, ok := value.([]any)
	if !ok {
		list = []any{value}
	}

	best, bestRank := "", 0

	for _, item := range list {
		var address string

		rank := 1

		switch typed := item.(type) {
		case nil:
			continue
		case string:
			address = typed
		case map[string]any:
			text, err := parseText("emails.value", typed[keyValue])
			if err != nil {
				return err
			}

			address = text

			if kind, isText := typed["type"].(string); isText && strings.EqualFold(kind, "work") {
				rank = 2
			}

			if primary, err := parseBool(typed["primary"]); err == nil && primary {
				rank = 3
			}
		default:
			return badRequest(scimTypeInvalidValue, "emails must be a list of objects")
		}

		if address != "" && rank > bestRank {
			best, bestRank = address, rank
		}
	}

	f.Attributes.Email = best

	return nil
}

func (f *userFields) validate() error {
	if f.UserName == "" {
		return badRequest(scimTypeInvalidValue, "userName is required")
	}

	return nil
}

// email is the address the account is found or created by: the email sent, else
// the userName when it is one.
func (f *userFields) email() string {
	if f.Attributes.Email != "" {
		return f.Attributes.Email
	}

	return f.UserName
}

// displayName is the best name for a new account.
func displayName(attributes *models.SCIMUserAttributes) string {
	if attributes.DisplayName != "" {
		return attributes.DisplayName
	}

	if attributes.Formatted != "" {
		return attributes.Formatted
	}

	return strings.TrimSpace(attributes.GivenName + " " + attributes.FamilyName)
}

func parseText(path string, value any) (string, error) {
	if value == nil {
		return "", nil
	}

	text, ok := value.(string)
	if !ok {
		return "", badRequest(scimTypeInvalidValue, "%s must be a string", path)
	}

	text = strings.TrimSpace(text)
	if len(text) > maxValueLength {
		return "", badRequest(scimTypeInvalidValue, "%s is longer than %d characters", path, maxValueLength)
	}

	return text, nil
}

// parseBool also takes the strings "True" and "False" that Microsoft Entra ID sends.
func parseBool(value any) (bool, error) {
	switch typed := value.(type) {
	case bool:
		return typed, nil
	case string:
		if parsed, err := strconv.ParseBool(strings.ToLower(typed)); err == nil {
			return parsed, nil
		}
	}

	return false, badRequest(scimTypeInvalidValue, "Expected true or false")
}

// groupFields is what a request can change on a group.
type groupFields struct {
	DisplayName string
	ExternalID  string
	// Members holds the ids of the members asked for.
	Members map[string]bool
	// Removed holds the ids taken out by name, Replaced is true when the whole
	// list was replaced. Both also cover the members the group resource does not
	// show: people the identity provider deactivated.
	Removed  map[string]bool
	Replaced bool
}

// memberPath matches one member: members[value eq "id"].
var memberPath = regexp.MustCompile(`(?i)^members\[\s*value\s+eq\s+"([^"]+)"\s*\]$`)

// parseGroup reads the body of a POST or a PUT.
func parseGroup(body map[string]any) (*groupFields, error) {
	fields := &groupFields{Members: map[string]bool{}, Removed: map[string]bool{}, Replaced: true}

	for path, value := range body {
		if err := fields.set(opReplace, path, value); err != nil {
			return nil, err
		}
	}

	return fields, fields.validate()
}

func (f *groupFields) apply(operations []PatchOperation) error {
	for i := range operations {
		operation := &operations[i]
		kind := strings.ToLower(operation.Op)

		var err error

		switch {
		case kind == opRemove:
			err = f.remove(operation)
		case kind != opAdd && kind != opReplace:
			err = badRequest(scimTypeInvalidSyntax, "Unknown operation %q", operation.Op)
		case operation.Path != "":
			err = f.set(kind, operation.Path, operation.Value)
		default:
			values, ok := operation.Value.(map[string]any)
			if !ok {
				return badRequest(scimTypeInvalidValue, "An operation without a path needs an object as its value")
			}

			for path, value := range values {
				if err = f.set(kind, path, value); err != nil {
					return err
				}
			}
		}

		if err != nil {
			return err
		}
	}

	return f.validate()
}

func (f *groupFields) set(kind, rawPath string, value any) error {
	var err error

	switch normalizePath(rawPath) {
	case attrDisplayName:
		f.DisplayName, err = parseText(rawPath, value)
	case attrExternalID:
		f.ExternalID, err = parseText(rawPath, value)
	case attrMembers:
		var ids []string

		if ids, err = parseMembers(value); err != nil {
			return err
		}

		if kind == opReplace {
			f.clear()
		}

		for _, id := range ids {
			f.Members[id] = true
			delete(f.Removed, id)
		}
	}

	return err
}

func (f *groupFields) remove(operation *PatchOperation) error {
	if match := memberPath.FindStringSubmatch(strings.TrimSpace(operation.Path)); match != nil {
		f.drop(match[1])

		return nil
	}

	switch normalizePath(operation.Path) {
	case attrExternalID:
		f.ExternalID = ""
	case attrDisplayName:
		f.DisplayName = ""
	case attrMembers:
		ids, err := parseMembers(operation.Value)
		if err != nil {
			return err
		}

		if operation.Value == nil {
			f.clear()
		}

		for _, id := range ids {
			f.drop(id)
		}
	default:
		return badRequest(scimTypeInvalidPath, "Cannot remove %q", operation.Path)
	}

	return nil
}

func (f *groupFields) clear() {
	f.Members = map[string]bool{}
	f.Replaced = true
}

func (f *groupFields) drop(id string) {
	delete(f.Members, id)
	f.Removed[id] = true
}

func (f *groupFields) validate() error {
	if f.DisplayName == "" {
		return badRequest(scimTypeInvalidValue, "displayName is required")
	}

	return nil
}

// parseMembers returns the ids of a list of members, or of a single one.
func parseMembers(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}

	list, ok := value.([]any)
	if !ok {
		list = []any{value}
	}

	ids := make([]string, 0, len(list))

	for _, item := range list {
		object, isObject := item.(map[string]any)
		if !isObject {
			return nil, badRequest(scimTypeInvalidValue, "members must be a list of objects")
		}

		id, isText := object[keyValue].(string)
		if !isText || id == "" {
			return nil, badRequest(scimTypeInvalidValue, "Every member needs a value")
		}

		ids = append(ids, id)
	}

	return ids, nil
}
