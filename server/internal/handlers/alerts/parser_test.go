package alerts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/incidents"
)

const sourceName = "Prometheus prod"

func parse(t *testing.T, body string) *incidents.SourceAlert {
	t.Helper()

	alert, err := parseAlert([]byte(body), sourceName)
	require.NoError(t, err)

	return alert
}

func TestParseStatus(t *testing.T) {
	t.Parallel()

	for status, ended := range map[string]bool{
		`"resolved"`: true, `"Resolved"`: true, `"OK"`: true, `"ok"`: true, `"Recovered"`: true, `" RECOVERED "`: true,
		`"firing"`: false, `"Triggered"`: false, `"Warn"`: false, `"No Data"`: false, `"resolved later"`: false,
		`""`: false, `null`: false, `12`: false, `{"a":1}`: false, `["resolved"]`: false,
	} {
		require.Equal(t, ended, parse(t, `{"status":`+status+`}`).Ended, status)
	}

	require.False(t, parse(t, `{}`).Ended, "no status is firing")
}

func TestParseFields(t *testing.T) {
	t.Parallel()

	const annotations = `"commonAnnotations":{"summary":"The summary","description":"The description"}`

	cases := map[string]struct {
		body string
		want incidents.SourceAlert
	}{
		"own fields": {
			`{"groupKey":"k","title":"The title","message":"The message","externalURL":"https://am.acme.com/#/alerts",` +
				annotations + `,"commonLabels":{"alertname":"DiskFull"}}`,
			incidents.SourceAlert{
				Key: "k", Title: "The title", Description: "The message", ExternalURL: "https://am.acme.com/#/alerts",
			},
		},
		"annotations": {
			`{` + annotations + `,"commonLabels":{"alertname":"DiskFull"}}`,
			incidents.SourceAlert{Key: "The summary", Title: "The summary", Description: "The description"},
		},
		"alert name": {
			`{"commonLabels":{"alertname":"DiskFull"}}`,
			incidents.SourceAlert{Key: "DiskFull", Title: "DiskFull"},
		},
		"nothing": {
			`{}`, incidents.SourceAlert{Key: "Alert from Prometheus prod", Title: "Alert from Prometheus prod"},
		},
		"unexpected types": {
			`{"groupKey":12,"title":["x"],"message":{"a":1},"externalURL":true,"commonLabels":"no",
				"commonAnnotations":[1],"alerts":{"a":1}}`,
			incidents.SourceAlert{Key: "Alert from Prometheus prod", Title: "Alert from Prometheus prod"},
		},
		"blank and multi-line": {
			`{"groupKey":"  ","title":" Disk\n full ","message":"  "}`,
			incidents.SourceAlert{Key: "Disk full", Title: "Disk full"},
		},
		"another scheme": {
			`{"title":"t","externalURL":"javascript:alert(1)"}`, incidents.SourceAlert{Key: "t", Title: "t"},
		},
		"no host": {
			`{"title":"t","externalURL":"https:///path"}`, incidents.SourceAlert{Key: "t", Title: "t"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, &tc.want, parse(t, tc.body))
		})
	}
}

func TestParseLimits(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	long := strings.Repeat("é", 5000)
	alert := parse(t, fmt.Sprintf(`{"title":%q,"message":%q,"externalURL":"https://acme.com/%s"}`, long, long, long))
	r.Equal(150, utf8.RuneCountInString(alert.Title))
	r.True(strings.HasSuffix(alert.Title, "…"))
	r.Equal(3000, utf8.RuneCountInString(alert.Description))
	r.Equal(long, alert.Key, "the whole title is the key: two long ones must not meet")
	r.Empty(alert.ExternalURL)

	labels := make([]string, 0, 80)
	for i := range 80 {
		labels = append(labels, fmt.Sprintf(`"label-%02d":%q`, i, long))
	}

	one := fmt.Sprintf(`{"status":"firing","annotations":{"summary":%q},"labels":{%s},
		"startsAt":"2027-01-02T10:00:00.123+02:00","generatorURL":"https://acme.com/%s"}`,
		long, strings.Join(labels, ","), long[:2000])
	alert = parse(t, `{"alerts":[`+strings.Repeat(one+",", 69)+`7]}`)
	r.Equal(70, alert.AlertCount)
	r.Len(alert.Alerts, 50)

	first, ok := alert.Alerts[0].(models.JSONMap)
	r.True(ok)
	r.Equal("2027-01-02T08:00:00Z", first["startsAt"])
	r.NotContains(first, "generatorUrl", "a link is never cut")

	summary, _ := first["summary"].(string)
	r.Equal(1000, utf8.RuneCountInString(summary))

	kept, _ := first["labels"].(map[string]any)
	r.Len(kept, 50)
	r.Contains(kept, "label-49")
	r.NotContains(kept, "label-50", "always the same labels")
}

func TestParseListedAlerts(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	alert := parse(t, `{"alerts":["odd",{},{"status":"firing","startsAt":"yesterday","generatorURL":"https://p.acme.com/g",
		"labels":{"instance":"db-1","empty":"","number":3},"annotations":{"summary":"db-1 is full"}}]}`)
	r.Equal(3, alert.AlertCount)
	r.Equal([]any{
		models.JSONMap{},
		models.JSONMap{
			"status": "firing", "summary": "db-1 is full", "generatorUrl": "https://p.acme.com/g",
			"labels": map[string]any{"instance": "db-1"},
		},
	}, alert.Alerts)
}

// FuzzParseAlert feeds the parser whatever another tool could post.
func FuzzParseAlert(f *testing.F) {
	fixtures, err := filepath.Glob("testdata/*.json")
	if err != nil {
		f.Fatal(err)
	}

	for _, name := range fixtures {
		body, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}

		f.Add(body)
	}

	f.Add([]byte(`{"title":"\u0000","alerts":[null,{"labels":{"a":1}}],"externalURL":"http://[::1"}`))

	f.Fuzz(func(t *testing.T, body []byte) {
		alert, err := parseAlert(body, sourceName)
		if err != nil {
			return
		}

		if alert.Key == "" || alert.Title == "" {
			t.Fatalf("no key or title for %q", body)
		}

		if utf8.RuneCountInString(alert.Title) > maxTitleRunes ||
			utf8.RuneCountInString(alert.Description) > maxDescriptionRunes || len(alert.Alerts) > maxListedAlerts {
			t.Fatalf("over the limits for %q", body)
		}

		for _, value := range []string{alert.Key, alert.Title, alert.Description} {
			if strings.ContainsRune(value, 0) || !utf8.ValidString(value) {
				t.Fatalf("PostgreSQL would refuse %q", value)
			}
		}

		if alert.ExternalURL != "" && !strings.HasPrefix(strings.ToLower(alert.ExternalURL), "http") {
			t.Fatalf("the link %q is not http", alert.ExternalURL)
		}
	})
}
