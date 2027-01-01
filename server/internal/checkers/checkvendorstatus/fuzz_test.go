package checkvendorstatus

import "testing"

// FuzzParsers gives one document to the parser of every status page provider.
func FuzzParsers(f *testing.F) {
	f.Add([]byte(`{"page":{"name":"acme"},"status":{"indicator":"none"},"components":[],"incidents":[]}`))
	f.Add([]byte(`<rss><channel><title>acme</title><item><title>Resolved</title></item></channel></rss>`))
	f.Add([]byte(`<feed><title>acme</title><entry><title>Down</title></entry></feed>`))
	f.Add([]byte(`{"data":[{"id":1,"name":"api","status":4}],"meta":{"pagination":{"total_pages":1}}}`))
	f.Add([]byte(`{"config":{"title":"acme"},"publicGroupList":[{"id":1,"monitorList":[{"id":1}]}],` +
		`"heartbeatList":{"1":[{"status":1}]}}`))
	f.Add([]byte("\xfe\xff\x00[\x00]"))

	parsers := map[string]func([]byte) (*summary, error){
		"aws": parseAWS, "betterstack": parseBetterStack, "feed": parseFeed, "gatus": parseGatus,
		"google products": parseGoogleProducts, "instatus": parseInstatus, "slack": parseSlack,
		"statusio": parseStatusIO, "statuspal": parseStatuspal, "summary": parseSummary,
		"uptimecom": parseUptimeCom, "uptimerobot": parseUptimeRobot,
		"google cloud": func(body []byte) (*summary, error) { return parseGoogleCloud(body, "https://acme.com") },
		"uptime kuma":  func(body []byte) (*summary, error) { return parseUptimeKuma(body, body) },
		"cachet": func(body []byte) (*summary, error) {
			components, _, err := parseCachetPage(body)

			return buildCachet(components), err
		},
	}

	f.Fuzz(func(t *testing.T, body []byte) {
		for name, parse := range parsers {
			if out, err := parse(body); err == nil && out == nil {
				t.Fatalf("%s: no summary and no error", name)
			}
		}
	})
}
