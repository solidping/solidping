package formats

import (
	"encoding/json"
	"testing"
)

// FuzzParse gives one health document to every format.
func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"status":"UP","components":{"db":{"status":"DOWN","details":{"error":"x"}}}}`))
	f.Add([]byte(`{"status":"pass","checks":{"cpu":[{"status":"warn","observedValue":85,"time":"2026-01-01T00:00Z"}]}}`))

	names := append(Names(), NameAuto)

	f.Fuzz(func(_ *testing.T, doc []byte) {
		var body map[string]any
		if json.Unmarshal(doc, &body) != nil {
			return
		}

		for _, name := range names {
			_, _ = Parse(name, "application/json", body)
		}
	})
}
