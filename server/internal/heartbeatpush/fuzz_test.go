package heartbeatpush

import (
	"encoding/hex"
	"math"
	"strings"
	"testing"
	"unicode"
)

// FuzzParseLine covers the lines an unauthenticated TCP or UDP client sends.
func FuzzParseLine(f *testing.F) {
	f.Add([]byte("SP1 acme/boiler token alive temp=21.5 fw=1.2"))
	f.Add([]byte("SP2 acme/boiler 1700000000 42 temp=21.5 00112233445566778899aabbccddeeff\r\n"))
	f.Add([]byte("SP2 acme/boiler 1700000000 18446744073709551615 00112233445566778899aabbccddeeff"))

	f.Fuzz(func(t *testing.T, line []byte) {
		beat, err := ParseLine(line)
		if err != nil {
			return
		}

		if beat.Org == "" || beat.Identifier == "" || strings.Contains(beat.Identifier, "/") {
			t.Fatalf("accepted target %q/%q", beat.Org, beat.Identifier)
		}

		if beat.Version == 2 {
			text := strings.TrimRight(string(line), " \t\r\n")
			if !strings.EqualFold(beat.Signed+" "+hex.EncodeToString(beat.MAC), text) {
				t.Fatalf("signed text %q does not cover line %q", beat.Signed, text)
			}

			if beat.Counter < 0 || beat.Timestamp < 0 {
				t.Fatalf("negative counter %d or timestamp %d", beat.Counter, beat.Timestamp)
			}
		}

		checkAnnotation(t, ParseAnnotation(beat.Annotation))
	})
}

// checkAnnotation fails on a stored text that holds a control character, and on
// a number JSON cannot hold.
func checkAnnotation(t *testing.T, annotation Annotation) {
	t.Helper()

	texts := make([]string, 0, 2+len(annotation.Text))
	texts = append(texts, annotation.Status, annotation.Raw)

	for _, value := range annotation.Text {
		texts = append(texts, value)
	}

	for _, text := range texts {
		if strings.ContainsFunc(text, unicode.IsControl) {
			t.Fatalf("control character kept in %q", text)
		}
	}

	for key, value := range annotation.Numeric {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			t.Fatalf("%s is %v", key, value)
		}
	}
}
