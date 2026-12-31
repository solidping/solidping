package scim

import (
	"regexp"
	"strconv"
	"strings"
)

// The filters identity providers send are equality tests, sometimes joined
// with "and": userName eq "alice@acme.com". Anything else is refused with
// invalidFilter, as RFC 7644 asks.

// filterTerm matches one `attribute eq value` and what follows it.
var filterTerm = regexp.MustCompile(
	`(?i)^\s*([a-z][a-z0-9:._$-]*(?:\[[^\]]*\](?:\.[a-z]+)?)?)\s+eq\s+("(?:[^"\\]|\\.)*"|true|false)\s*(?:and\s+(.+))?$`)

// parseFilter returns the value each attribute must equal, by lowercase
// attribute name without its schema. An empty filter returns nil.
func parseFilter(filter string) (map[string]string, error) {
	if strings.TrimSpace(filter) == "" {
		return nil, nil //nolint:nilnil // no filter is not an error.
	}

	terms := map[string]string{}

	for rest := filter; rest != ""; {
		match := filterTerm.FindStringSubmatch(rest)
		if match == nil {
			return nil, badRequest(scimTypeInvalidFilter,
				"Unsupported filter: only equality tests (attribute eq \"value\") joined with \"and\" are supported")
		}

		value := match[2]
		if strings.HasPrefix(value, `"`) {
			unquoted, err := strconv.Unquote(value)
			if err != nil {
				return nil, badRequest(scimTypeInvalidFilter, "Invalid string in the filter")
			}

			value = unquoted
		}

		name := normalizePath(match[1])
		if strings.HasPrefix(name, "emails") {
			name = attrEmails
		}

		if previous, seen := terms[name]; seen && previous != value {
			return nil, badRequest(scimTypeInvalidFilter, "The filter tests %s twice", name)
		}

		terms[name] = value
		rest = match[3]
	}

	return terms, nil
}

// normalizePath lowercases an attribute path and drops the schema prefix it may
// carry: attribute names have no case (RFC 7643 section 2.1).
func normalizePath(path string) string {
	path = strings.ToLower(strings.TrimSpace(path))
	path = strings.TrimPrefix(path, strings.ToLower(schemaUser)+":")

	return strings.TrimPrefix(path, strings.ToLower(schemaGroup)+":")
}

// checkFilter refuses a filter on an attribute the resource cannot be searched by.
func checkFilter(terms map[string]string, allowed ...string) error {
	for name := range terms {
		known := false

		for _, candidate := range allowed {
			known = known || candidate == name
		}

		if !known {
			return badRequest(scimTypeInvalidFilter, "Filtering on %s is not supported", name)
		}
	}

	return nil
}
