// Package scim lets the identity provider of an organization (Okta, Microsoft
// Entra ID...) manage its members and teams over SCIM 2.0 (spec 2026-12-30-03):
// RFC 7643 for the resources, RFC 7644 for the protocol. A SCIM user is a
// membership of the organization, a SCIM group is one of its teams.
package scim

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

const (
	schemaUser          = "urn:ietf:params:scim:schemas:core:2.0:User"
	schemaGroup         = "urn:ietf:params:scim:schemas:core:2.0:Group"
	schemaSchema        = "urn:ietf:params:scim:schemas:core:2.0:Schema"
	schemaResourceType  = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
	schemaProviderConf  = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	schemaListResponse  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	schemaError         = "urn:ietf:params:scim:api:messages:2.0:Error"
	resourceUser        = "User"
	resourceGroup       = "Group"
	contentType         = "application/scim+json"
	maxResults          = 200
	maxPatchOperations  = 1000
	maxRequestBodyBytes = 2 << 20
)

// The scimType values of RFC 7644 section 3.12 used here.
const (
	scimTypeUniqueness    = "uniqueness"
	scimTypeInvalidValue  = "invalidValue"
	scimTypeInvalidPath   = "invalidPath"
	scimTypeInvalidFilter = "invalidFilter"
	scimTypeInvalidSyntax = "invalidSyntax"
)

// Error is an answer the identity provider can show to its administrator.
type Error struct {
	Status int
	// Type is the optional scimType.
	Type   string
	Detail string
}

func (e *Error) Error() string {
	return e.Detail
}

func badRequest(scimType, format string, args ...any) error {
	return &Error{Status: http.StatusBadRequest, Type: scimType, Detail: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) error {
	return &Error{Status: http.StatusConflict, Type: scimTypeUniqueness, Detail: fmt.Sprintf(format, args...)}
}

func refused(format string, args ...any) error {
	return &Error{Status: http.StatusForbidden, Detail: fmt.Sprintf(format, args...)}
}

func notFound(resource, uid string) error {
	return &Error{Status: http.StatusNotFound, Detail: fmt.Sprintf("%s %s not found", resource, uid)}
}

var (
	// ErrUnauthorized refuses a request without the organization's SCIM token.
	ErrUnauthorized = errors.New("invalid SCIM token")
	// ErrUnavailable refuses to connect the identity provider of an organization
	// that proved no domain, on the hosted service.
	ErrUnavailable = errors.New("SCIM provisioning needs a verified domain on the hosted service")
	// ErrInvalidToken is returned for a token request that cannot be accepted.
	ErrInvalidToken = errors.New("invalid SCIM token request")
	// ErrTokenNotFound is returned when the token to revoke does not exist.
	ErrTokenNotFound = errors.New("SCIM token not found")
	// ErrNotConnected is returned when there is no connection to end.
	ErrNotConnected = errors.New("no identity provider is connected")
	// ErrOrganizationNotFound is returned when the organization does not exist.
	ErrOrganizationNotFound = errors.New("organization not found")
)

type meta struct {
	ResourceType string    `json:"resourceType"`
	Created      time.Time `json:"created"`
	LastModified time.Time `json:"lastModified"`
	Location     string    `json:"location"`
}

type nameResource struct {
	Formatted  string `json:"formatted,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
}

type emailResource struct {
	Value   string `json:"value"`
	Type    string `json:"type"`
	Primary bool   `json:"primary"`
}

// UserResource is a SCIM user.
type UserResource struct {
	Schemas     []string        `json:"schemas"`
	ID          string          `json:"id"`
	ExternalID  string          `json:"externalId,omitempty"`
	UserName    string          `json:"userName"`
	Name        *nameResource   `json:"name,omitempty"`
	DisplayName string          `json:"displayName,omitempty"`
	Emails      []emailResource `json:"emails"`
	Active      bool            `json:"active"`
	Meta        meta            `json:"meta"`
}

type memberResource struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Ref     string `json:"$ref,omitempty"`
}

// GroupResource is a SCIM group.
type GroupResource struct {
	Schemas     []string          `json:"schemas"`
	ID          string            `json:"id"`
	ExternalID  string            `json:"externalId,omitempty"`
	DisplayName string            `json:"displayName"`
	Members     *[]memberResource `json:"members,omitempty"`
	Meta        meta              `json:"meta"`
}

// ListResponse is a page of resources.
type ListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"` //nolint:tagliatelle // the name of the protocol.
}

// ListQuery is the query of a list request.
type ListQuery struct {
	Filter string
	// StartIndex counts from 1.
	StartIndex int
	// Count is nil when the request names none.
	Count *int
	// ExcludeMembers leaves the members out of the groups.
	ExcludeMembers bool
}

// PatchRequest is the body of a PATCH (RFC 7644 section 3.5.2).
type PatchRequest struct {
	Operations []PatchOperation `json:"Operations"` //nolint:tagliatelle // the name of the protocol.
}

// PatchOperation is one change of a PATCH.
type PatchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

// page cuts the asked page out of every match and wraps it.
func page[T any](items []T, query ListQuery, render func(T) any) *ListResponse {
	start := max(query.StartIndex, 1)
	count := maxResults

	if query.Count != nil {
		count = min(max(*query.Count, 0), maxResults)
	}

	from := min(start-1, len(items))
	until := min(from+count, len(items))
	resources := make([]any, 0, until-from)

	for _, item := range items[from:until] {
		resources = append(resources, render(item))
	}

	return &ListResponse{
		Schemas:      []string{schemaListResponse},
		TotalResults: len(items),
		StartIndex:   start,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}
}
