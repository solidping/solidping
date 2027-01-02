package plugins

import (
	"encoding/json"
	"testing"
)

// FuzzParseNagiosOutput covers the output of a Nagios plugin. Its metrics are
// stored as JSON.
func FuzzParseNagiosOutput(f *testing.F) {
	f.Add("DISK OK | '/var log'=42MB;80;90;0;100 used=12.5%\nmore | inodes=3")
	f.Add("| a=99999999999999999999999999999999999")

	f.Fuzz(func(t *testing.T, stdout string) {
		_, metrics := parseNagiosOutput(stdout)
		if _, err := json.Marshal(metrics); err != nil {
			t.Fatalf("metrics %v: %v", metrics, err)
		}
	})
}
