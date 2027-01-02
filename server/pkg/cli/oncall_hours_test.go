package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

const (
	officeUID = "00000000-0000-0000-0000-000000000001"
	nightsUID = "00000000-0000-0000-0000-000000000002"
	closedUID = "00000000-0000-0000-0000-000000000003"
	daveUID   = "00000000-0000-0000-0000-000000000004"

	scheduleCommon = `"timezone":"UTC","rotationType":"daily","handoffTime":"09:00","startAt":"2027-01-01T00:00:00Z",` +
		`"icalEnabled":false,"createdAt":"2027-01-01T00:00:00Z","updatedAt":"2027-01-01T00:00:00Z"`
	officeJSON = `{"uid":"` + officeUID + `","name":"Office",` + scheduleCommon + `,` +
		`"activeHours":[{"days":[0,1],"from":"09:00","to":"18:00"}],"offHoursScheduleUid":"` + nightsUID + `",` +
		`"currentlyOnCall":{"uid":"` + daveUID + `","name":"Dave","email":"dave@acme.test",` +
		`"scheduleUid":"` + nightsUID + `"}}`
	nightsJSON = `{"uid":"` + nightsUID + `","name":"Nights",` + scheduleCommon + `,` +
		`"activeHours":null,"offHoursScheduleUid":null,` +
		`"currentlyOnCall":{"uid":"` + daveUID + `","name":"Dave","email":"dave@acme.test",` +
		`"scheduleUid":"` + nightsUID + `"}}`
	closedJSON = `{"uid":"` + closedUID + `","name":"Closed",` + scheduleCommon + `,` +
		`"activeHours":[{"days":[0],"from":"09:00","to":"18:00"}],"offHoursScheduleUid":null,` +
		`"nextActiveAt":"2027-01-04T09:00:00Z"}`
	emptyJSON = `{"uid":"00000000-0000-0000-0000-000000000005","name":"Empty",` + scheduleCommon + `,` +
		`"activeHours":null,"offHoursScheduleUid":null}`
	slotsJSON = `{"data":[` +
		`{"userUid":"` + daveUID + `","scheduleUid":"` + nightsUID + `","overrideUid":null,` +
		`"from":"2027-01-04T00:00:00Z","to":"2027-01-04T09:00:00Z"},` +
		`{"userUid":null,"scheduleUid":null,"overrideUid":null,"from":"2027-01-04T09:00:00Z","to":"2027-01-04T18:00:00Z"}]}`
)

// runOncallCLI runs `sp oncall <args>` against a fake server. It returns what went
// to stdout and the body of the last write.
func runOncallCLI(t *testing.T, listStatus int, args ...string) (string, string, error) {
	t.Helper()

	var (
		lock sync.Mutex
		sent string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)

		lock.Lock()
		defer lock.Unlock()

		w.Header().Set("Content-Type", "application/json")

		switch path := req.URL.Path; {
		case req.Method == http.MethodPost:
			sent = string(body)

			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(officeJSON))
		case req.Method == http.MethodPatch:
			sent = string(body)
			_, _ = w.Write([]byte(officeJSON))
		case strings.HasSuffix(path, "/preview"):
			_, _ = w.Write([]byte(slotsJSON))
		case strings.HasSuffix(path, closedUID):
			_, _ = w.Write([]byte(closedJSON))
		case strings.HasSuffix(path, officeUID):
			_, _ = w.Write([]byte(officeJSON))
		default:
			w.WriteHeader(listStatus)
			all := strings.Join([]string{officeJSON, nightsJSON, closedJSON, emptyJSON}, ",")
			_, _ = w.Write([]byte(`{"data":[` + all + `]}`))
		}
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	t.Setenv("HOME", home)

	cfgDir := filepath.Join(home, ".config", "solidping")
	require.NoError(t, os.MkdirAll(cfgDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "settings.json"),
		[]byte(`{"url":"`+srv.URL+`","org":"acme","auth":{"pat":"sp_pat_test"}}`), 0o600))

	out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)

	origOut := os.Stdout
	os.Stdout = out

	root := &cli.Command{
		Name: "sp", Flags: GetGlobalFlags(), Commands: GetCommands(),
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
	}
	runErr := root.Run(t.Context(), append([]string{"sp", "-o", "text", "oncall"}, args...))

	os.Stdout = origOut

	require.NoError(t, out.Close())

	printed, err := os.ReadFile(out.Name())
	require.NoError(t, err)

	lock.Lock()
	defer lock.Unlock()

	return string(printed), sent, runErr
}

//nolint:paralleltest // replaces os.Stdout and HOME
func TestOncallNamesTheScheduleThatAnswers(t *testing.T) {
	out, _, err := runOncallCLI(t, http.StatusOK, "list")
	require.NoError(t, err)
	require.Contains(t, out, "Dave, via Nights")
	require.Contains(t, out, "nobody until 2027-01-04T09:00:00Z")

	out, _, err = runOncallCLI(t, http.StatusOK, "get", officeUID)
	require.NoError(t, err)
	require.Contains(t, out, "Hours:        mon,tue 09:00-18:00")
	require.Contains(t, out, "Other hours:  Nights")
	require.Contains(t, out, "On-call now:  Dave, via Nights")

	out, _, err = runOncallCLI(t, http.StatusOK, "get", closedUID)
	require.NoError(t, err)
	require.Contains(t, out, "Other hours:  nobody, a page waits")

	out, _, err = runOncallCLI(t, http.StatusOK, "preview", officeUID)
	require.NoError(t, err)
	require.Contains(t, out, "Nights")
	require.Contains(t, out, "nobody")

	// Without the names, the UID.
	out, _, err = runOncallCLI(t, http.StatusInternalServerError, "preview", officeUID)
	require.NoError(t, err)
	require.Contains(t, out, nightsUID)
}

//nolint:paralleltest // replaces os.Stdout and HOME
func TestOncallHoursFlags(t *testing.T) {
	create := []string{
		"create", "--name", "Office", "--timezone", "UTC", "--rotation-type", "daily", "--handoff-time", "09:00",
	}

	_, sent, err := runOncallCLI(t, http.StatusOK, append(create,
		"--hours", "mon-wed 09:00-18:00", "--hours", "sat,sun 10:00-12:00", "--off-hours-schedule", nightsUID)...)
	require.NoError(t, err)
	require.Contains(t, sent, `"activeHours":[{"days":[0,1,2],"from":"09:00","to":"18:00"},`+
		`{"days":[5,6],"from":"10:00","to":"12:00"}]`)
	require.Contains(t, sent, `"offHoursScheduleUid":"`+nightsUID+`"`)

	// A rename leaves the hours alone; a field to clear is null.
	_, sent, err = runOncallCLI(t, http.StatusOK, "update", "--name", "Desk", officeUID)
	require.NoError(t, err)
	require.JSONEq(t, `{"name":"Desk"}`, sent)

	_, sent, err = runOncallCLI(t, http.StatusOK, "update", "--always", officeUID)
	require.NoError(t, err)
	require.JSONEq(t, `{"activeHours":null}`, sent)

	_, sent, err = runOncallCLI(t, http.StatusOK, "update", "--off-hours-schedule", "none", officeUID)
	require.NoError(t, err)
	require.JSONEq(t, `{"offHoursScheduleUid":null}`, sent)

	for _, args := range [][]string{
		{"--hours", "someday 09:00-18:00"},
		{"--hours", "mon 09:00"},
		{"--hours", "mon"},
		{"--hours", "mon 09:00 - 18:00"},
		{"--off-hours-schedule", "x"},
		{"--always", "--hours", "mon 09:00-18:00"},
	} {
		_, sent, err = runOncallCLI(t, http.StatusOK, append(append([]string{"update"}, args...), officeUID)...)
		require.Error(t, err, args)
		require.Empty(t, sent, args)
	}

	_, _, err = runOncallCLI(t, http.StatusOK, append(create, "--hours", "x")...)
	require.Error(t, err)
}

func TestParseOncallDays(t *testing.T) {
	t.Parallel()

	days, ok := parseOncallDays("sat-mon")
	require.True(t, ok)
	require.Equal(t, []int{5, 6, 0}, days)
}
