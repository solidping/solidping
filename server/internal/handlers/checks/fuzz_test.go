package checks

import "testing"

// FuzzParseManifest covers the JSON or YAML document of an import.
func FuzzParseManifest(f *testing.F) {
	f.Add([]byte(`{"version":1,"checks":[{"name":"api","type":"http","config":{"url":"https://acme.com"}}]}`))
	f.Add([]byte("version: 1\nchecks:\n  - &a\n    name: api\n    type: http\n  - *a\n"))

	f.Fuzz(func(t *testing.T, body []byte) {
		if doc, err := ParseManifest(body, ""); err == nil && doc == nil {
			t.Fatal("no document and no error")
		}
	})
}
