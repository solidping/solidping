package scim

import "github.com/fclairamb/solidping/server/internal/db/models"

// The discovery documents of RFC 7643 sections 5 to 7: what an identity
// provider reads to know what this server supports.

const (
	keySupported = "supported"
	keySchemas   = "schemas"
	keyMeta      = "meta"
)

func discoveryMeta(base, kind, path string) map[string]any {
	return map[string]any{"resourceType": kind, "location": base + path}
}

func (s *Service) providerConfig(org *models.Organization) map[string]any {
	unsupported := map[string]any{keySupported: false}

	return map[string]any{
		keySchemas:         []string{schemaProviderConf},
		"documentationUri": "https://docs.solidping.io/configuration/scim",
		"patch":            map[string]any{keySupported: true},
		"bulk":             map[string]any{keySupported: false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":           map[string]any{keySupported: true, "maxResults": maxResults},
		"changePassword":   unsupported,
		"sort":             unsupported,
		"etag":             unsupported,
		"authenticationSchemes": []map[string]any{{
			"type":        "oauthbearertoken",
			attrName:      "Bearer token",
			"description": "The SCIM token created in the settings of the organization",
			"primary":     true,
		}},
		keyMeta: discoveryMeta(s.baseURL(org), "ServiceProviderConfig", "/ServiceProviderConfig"),
	}
}

func (s *Service) resourceTypes(org *models.Organization) []any {
	resourceType := func(name, endpoint, schema string) map[string]any {
		return map[string]any{
			keySchemas: []string{schemaResourceType},
			"id":       name,
			attrName:   name,
			"endpoint": endpoint,
			"schema":   schema,
			keyMeta:    discoveryMeta(s.baseURL(org), "ResourceType", "/ResourceTypes/"+name),
		}
	}

	return []any{
		resourceType(resourceUser, "/Users", schemaUser),
		resourceType(resourceGroup, "/Groups", schemaGroup),
	}
}

// attribute describes one attribute of a schema.
func attribute(name, kind string, required, multiple bool, sub ...map[string]any) map[string]any {
	described := map[string]any{
		attrName: name, "type": kind, "multiValued": multiple, "required": required,
		"caseExact": false, "mutability": "readWrite", "returned": "default", "uniqueness": "none",
	}

	if len(sub) > 0 {
		described["subAttributes"] = sub
	}

	return described
}

func (s *Service) schemas(org *models.Organization) []any {
	text := func(name string) map[string]any { return attribute(name, "string", false, false) }

	userName := attribute("userName", "string", true, false)
	userName["uniqueness"] = "server"

	schema := func(id, name string, attributes ...map[string]any) map[string]any {
		return map[string]any{
			keySchemas: []string{schemaSchema}, "id": id, attrName: name, "attributes": attributes,
			keyMeta: discoveryMeta(s.baseURL(org), "Schema", "/Schemas/"+id),
		}
	}

	return []any{
		schema(
			schemaUser, resourceUser,
			userName,
			text("displayName"),
			attribute(attrName, "complex", false, false, text("formatted"), text("givenName"), text("familyName")),
			attribute("emails", "complex", false, true,
				text("value"), text("type"), attribute("primary", "boolean", false, false)),
			attribute("active", "boolean", false, false),
		),
		schema(
			schemaGroup, resourceGroup,
			attribute("displayName", "string", true, false),
			attribute("members", "complex", false, true, text("value"), text("display")),
		),
	}
}
