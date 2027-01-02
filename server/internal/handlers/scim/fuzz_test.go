package scim

import "testing"

// FuzzParseFilter covers the filter an identity provider sends.
func FuzzParseFilter(f *testing.F) {
	f.Add(`userName eq "alice@acme.com"`)
	f.Add(`emails[type eq "work"].value eq "alice@acme.com" and active eq true`)

	f.Fuzz(func(t *testing.T, filter string) {
		terms, err := parseFilter(filter)
		if err != nil {
			return
		}

		for name := range terms {
			if name == "" {
				t.Fatalf("filter %q tests an attribute without a name", filter)
			}
		}

		_ = checkFilter(terms, attrEmails)
	})
}
