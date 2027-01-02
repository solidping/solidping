package evidencepack

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/monitoringcoverage"
)

var errClosed = errors.New("closed")

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, errClosed }

// TestWriteCoverageCSV: the header, a neutralized formula cell, and a failing
// destination reported.
func TestWriteCoverageCSV(t *testing.T) {
	t.Parallel()

	report := &monitoringcoverage.Report{
		Checks: []monitoringcoverage.CheckRouting{{
			CheckUID: "c1", Name: "=SUM(A1)", Type: "http", Routing: monitoringcoverage.RoutingNone,
			Reason: monitoringcoverage.ReasonNoPolicy, Channels: []string{},
		}},
	}

	var out bytes.Buffer
	require.NoError(t, WriteCoverageCSV(&out, report))
	require.Contains(t, out.String(), "kind,subject_uid,subject_name,status,detail,from,to,seconds,actor\n")
	require.NotContains(t, out.String(), ",=SUM")

	require.ErrorIs(t, WriteCoverageCSV(closedWriter{}, report), errClosed)
}

// TestPolicyRecordsOffHours: the hours without anybody are a policy_info row,
// never a policy_gap one, and a policy with nothing else is still "ok".
func TestPolicyRecordsOffHours(t *testing.T) {
	t.Parallel()

	offHours := monitoringcoverage.Gap{Step: 1, Kind: monitoringcoverage.GapScheduleOffHours, Detail: "the page waits"}
	emptyStep := monitoringcoverage.Gap{Step: 2, Kind: monitoringcoverage.GapEmptyStep, Detail: "no target"}

	for name, testCase := range map[string]struct {
		gaps []monitoringcoverage.Gap
		want [][2]string
	}{
		"none": {nil, [][2]string{{"policy_gap", "ok"}}},
		"information": {
			[]monitoringcoverage.Gap{offHours},
			[][2]string{{"policy_gap", "ok"}, {"policy_info", "schedule_off_hours"}},
		},
		"mixed": {
			[]monitoringcoverage.Gap{offHours, emptyStep},
			[][2]string{{"policy_info", "schedule_off_hours"}, {"policy_gap", "empty_step"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			records := policyRecords(&monitoringcoverage.PolicyCoverage{PolicyUID: "p1", Name: "Office", Gaps: testCase.gaps})
			got := make([][2]string, 0, len(records))

			for _, record := range records {
				require.Len(t, record, len(coverageHeader))
				got = append(got, [2]string{record[0], record[3]})
			}

			require.Equal(t, testCase.want, got)
		})
	}
}
