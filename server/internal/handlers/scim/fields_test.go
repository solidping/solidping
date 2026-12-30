package scim

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestParseFilter(t *testing.T) {
	t.Parallel()

	for filter, want := range map[string]map[string]string{
		``:                                nil,
		`userName eq "alice@acme.com"`:    {attrUserName: "alice@acme.com"},
		`USERNAME Eq "a \"b\" and c"`:     {attrUserName: `a "b" and c`},
		`externalId eq "1" and id eq "2"`: {attrExternalID: "1", attrID: "2"},
		`emails[type eq "work"].value eq "alice@acme.com"`:                        {attrEmails: "alice@acme.com"},
		`urn:ietf:params:scim:schemas:core:2.0:User:userName eq "alice@acme.com"`: {attrUserName: "alice@acme.com"},
		`active eq true`: {attrActive: "true"},
	} {
		got, err := parseFilter(filter)
		require.NoError(t, err, filter)
		require.Equal(t, want, got, filter)
	}

	for _, filter := range []string{
		`userName sw "a"`, `userName eq "a" or userName eq "b"`, `userName pr`, `not (userName eq "a")`,
		`userName eq "a" and userName eq "b"`, `userName eq a`,
	} {
		_, err := parseFilter(filter)
		require.Error(t, err, filter)
	}
}

func operations(t *testing.T, raw string) []PatchOperation {
	t.Helper()

	var list []PatchOperation
	require.NoError(t, json.Unmarshal([]byte(raw), &list))

	return list
}

func TestUserPatch(t *testing.T) {
	t.Parallel()

	base := userFields{
		UserName: "alice", ExternalID: "1", Active: true,
		Attributes: models.SCIMUserAttributes{GivenName: "Alice", Email: "alice@acme.com"},
	}

	tests := []struct {
		name, patch string
		want        func(*userFields)
	}{
		{"okta_deactivates", `[{"op":"replace","value":{"active":false}}]`, func(f *userFields) { f.Active = false }},
		{"entra_deactivates", `[{"op":"Replace","path":"active","value":"False"}]`, func(f *userFields) { f.Active = false }},
		{
			"entra_dotted_keys", `[{"op":"Add","value":{"name.familyName":"Martin","title":"CTO"}}]`,
			func(f *userFields) { f.Attributes.FamilyName = "Martin" },
		},
		{
			"work_email", `[{"op":"replace","path":"emails[type eq \"work\"].value","value":"a@acme.com"}]`,
			func(f *userFields) { f.Attributes.Email = "a@acme.com" },
		},
		{
			"home_email",
			`[{"op":"replace","path":"emails[type eq \"home\"].value","value":"a@acme.com"}]`, func(*userFields) {},
		},
		{
			"remove", `[{"op":"remove","path":"externalId"},{"op":"remove","path":"name"}]`,
			func(f *userFields) { f.ExternalID, f.Attributes.GivenName = "", "" },
		},
		{
			"unknown_attribute", `[{"op":"add","path":"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:manager",` +
				`"value":{"value":"1"}}]`,
			func(*userFields) {},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, want := base, base
			test.want(&want)
			require.NoError(t, got.apply(operations(t, test.patch)))
			require.Equal(t, want, got)
		})
	}

	for _, patch := range []string{
		`[{"op":"remove","path":"userName"}]`, `[{"op":"move","path":"userName"}]`,
		`[{"op":"replace","value":"x"}]`, `[{"op":"replace","path":"active","value":"maybe"}]`,
	} {
		got := base
		require.Error(t, got.apply(operations(t, patch)), patch)
	}
}

func TestEmailsKeepThePrimaryOne(t *testing.T) {
	t.Parallel()

	fields, err := parseUser(map[string]any{
		"userName": "alice",
		"emails": []any{
			map[string]any{"value": "home@acme.com", "type": "home"},
			map[string]any{"value": "work@acme.com", "type": "work"},
			map[string]any{"value": "main@acme.com", "primary": true},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "main@acme.com", fields.email())
	require.True(t, fields.Active)
}

func TestGroupPatch(t *testing.T) {
	t.Parallel()

	fresh := func() *groupFields {
		return &groupFields{DisplayName: "Ops", Members: map[string]bool{"a": true, "b": true}, Removed: map[string]bool{}}
	}

	tests := []struct {
		name, patch string
		want        map[string]bool
	}{
		{"add", `[{"op":"Add","path":"members","value":[{"value":"c"}]}]`, map[string]bool{"a": true, "b": true, "c": true}},
		{
			"add_without_path", `[{"op":"add","value":{"members":[{"value":"c"}]}}]`,
			map[string]bool{"a": true, "b": true, "c": true},
		},
		{"replace", `[{"op":"replace","path":"members","value":[{"value":"c"}]}]`, map[string]bool{"c": true}},
		{"remove_filter", `[{"op":"remove","path":"members[value eq \"a\"]"}]`, map[string]bool{"b": true}},
		{"remove_values", `[{"op":"Remove","path":"members","value":[{"value":"a"}]}]`, map[string]bool{"b": true}},
		{"remove_empty_list", `[{"op":"Remove","path":"members","value":[]}]`, map[string]bool{"a": true, "b": true}},
		{"remove_all", `[{"op":"remove","path":"members"}]`, map[string]bool{}},
		{"okta_rename", `[{"op":"replace","value":{"id":"x","displayName":"Ops"}}]`, map[string]bool{"a": true, "b": true}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			fields := fresh()
			require.NoError(t, fields.apply(operations(t, test.patch)))
			require.Equal(t, test.want, fields.Members)
		})
	}

	for _, patch := range []string{
		`[{"op":"remove","path":"displayName"}]`, `[{"op":"remove","path":"owners"}]`,
		`[{"op":"add","path":"members","value":["a"]}]`,
	} {
		require.Error(t, fresh().apply(operations(t, patch)), patch)
	}
}
