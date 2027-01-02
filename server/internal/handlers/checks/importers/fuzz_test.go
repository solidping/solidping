package importers

import (
	"encoding/json"
	"testing"
)

// FuzzConvert covers the export files of other monitoring tools. The converters
// that read an API instead of a file are left out.
func FuzzConvert(f *testing.F) {
	f.Add([]byte("endpoints:\n  - name: api\n    url: https://acme.com\n    interval: 60s\n" +
		"    conditions: [\"[STATUS] == 200\"]\n"))
	f.Add([]byte(`{"version":"1.23","monitorList":[{"id":1,"name":"api","type":"http",` +
		`"url":"https://acme.com","interval":60}]}`))
	f.Add([]byte(`{"monitors":[{"id":1,"friendly_name":"api","url":"https://acme.com","type":1,"interval":300}]}`))
	f.Add([]byte(`{"title":"login","steps":[{"type":"navigate","url":"https://acme.com"},` +
		`{"type":"click","selectors":[["#a"]]}]}`))

	converters := []Converter{
		&GatusConverter{}, &UptimeKumaConverter{}, &UptimeRobotConverter{}, &ChromeRecorderConverter{},
	}

	f.Fuzz(func(t *testing.T, input []byte) {
		for _, converter := range converters {
			result, err := converter.Convert(input)
			if err != nil {
				continue
			}

			if _, err = json.Marshal(result.Document); err != nil {
				t.Fatalf("%s: %v", converter.Source(), err)
			}
		}
	})
}
