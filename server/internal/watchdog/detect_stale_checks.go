package watchdog

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/checks"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// SubjectStaleChecks is the stable subject of the stale-checks anomaly: one
// anomaly per run carrying a count, never one per check.
const SubjectStaleChecks = "unexplained"

// SubjectStaleChecksChosenAgent is the subject of the second stale-checks
// anomaly: the stale checks whose chosen agent cannot run them (spec
// 2026-12-30-02). The organization's to fix, never the operator's.
const SubjectStaleChecksChosenAgent = "chosen-agent"

// staleChecksReported is how many of the longest-silent checks the digest names.
const staleChecksReported = 3

// staleCheck is one stale check the dark-region detector does not explain.
type staleCheck struct {
	ref      string
	orgUID   string
	orgSlug  string
	regions  []string
	silentAt time.Time
	silence  time.Duration

	// The check itself, to judge the agent chosen for it.
	agentUID  *string
	checkType string
	sealed    *string
}

// detectStaleChecks reports checks in the `stale` ("No data") status whose
// placement regions are NOT all dark or asleep (spec 2026-09-25-02 §6, issue
// #1395: a region whose only agents sleep within their declared idle window
// explains its stale checks too).
//
// A stale check in a dark region is already reported — by the dark-region
// detector, and to the org by the region notice — so counting it here would
// report the same outage twice. What is left is the platform bug class: a
// check whose region is alive but which still produced nothing (a stuck
// scheduler, a lease leak, rate limiting, a claim bug). Only the operator can
// fix those, and nothing else surfaces them.
//
// It reads the SAME RegionHealth report the dark-region detector evaluated, so
// "dark" has one definition per run. Without that report it cannot tell a
// region outage from a platform bug, and fails rather than guess.
func (s *Service) detectStaleChecks(
	ctx context.Context, cfg *Config, report *checks.RegionHealthReport,
) ([]Anomaly, error) {
	if report == nil {
		// Deliberately a failure, not an empty result: reporting every stale
		// check would double-report a region outage, reporting none would read
		// as "healthy". Only this detector's DEPENDENTS go down with region
		// health — fleet-collapse and stale-incidents are unaffected.
		return nil, fmt.Errorf("%w: cannot tell dark regions from platform bugs", ErrRegionHealthUnavailable)
	}

	placements, err := s.db.ListStaleCheckPlacements(ctx)
	if err != nil {
		return nil, fmt.Errorf("list stale checks: %w", err)
	}

	now := s.now()

	blamed, placements, err := s.splitByChosenAgent(ctx, placements, now)
	if err != nil {
		return nil, err
	}

	var anomalies []Anomaly

	if unexplained := unexplainedStaleChecks(placements, report, now); len(unexplained) > 0 {
		anomaly := staleChecksAnomaly(unexplained, cfg)
		if limited := s.rateLimitedOrgs(ctx, unexplained); len(limited) > 0 {
			anomaly.Detail += "\n" + strings.Join(limited, "\n")
		}

		anomalies = append(anomalies, anomaly)
	}

	if len(blamed) > 0 {
		anomalies = append(anomalies, chosenAgentAnomaly(blamed))
	}

	return anomalies, nil
}

// blamedCheck is a stale check its chosen agent explains.
type blamedCheck struct {
	staleCheck
	agentName string
	reason    checkagent.Reason
}

// splitByChosenAgent takes out of the placements the checks whose chosen agent
// does not run them, longest-silent first, and returns the other placements. A
// failed read of the agents fails the detector: it must not guess.
func (s *Service) splitByChosenAgent(
	ctx context.Context, placements []models.StaleCheckPlacement, now time.Time,
) ([]blamedCheck, []models.StaleCheckPlacement, error) {
	var uids []string

	for i := range placements {
		if uid := placements[i].AgentUID; uid != nil && !slices.Contains(uids, *uid) {
			uids = append(uids, *uid)
		}
	}

	if len(uids) == 0 {
		return nil, placements, nil
	}

	chosen, err := checkagent.LoadAcrossOrgs(ctx, s.db.DB(), uids)
	if err != nil {
		return nil, nil, err
	}

	judge := &agentJudge{service: s, chosen: chosen, now: now, capabilities: map[string]agentCapabilities{}}
	others := make([]models.StaleCheckPlacement, 0, len(placements))
	seen := make(map[string]bool, len(placements))

	var blamed []blamedCheck

	for i := range placements {
		placement := &placements[i]
		if placement.AgentUID == nil {
			others = append(others, *placement)

			continue
		}

		// One row per job: the check is judged once, on its first one.
		isBlamed, known := seen[placement.CheckUID]
		if !known {
			check := newStaleCheck(placement, now)

			reason, name, judgeErr := judge.reason(ctx, &check)
			if judgeErr != nil {
				return nil, nil, judgeErr
			}

			isBlamed = reason != checkagent.ReasonNone
			seen[placement.CheckUID] = isBlamed

			if isBlamed {
				blamed = append(blamed, blamedCheck{staleCheck: check, agentName: name, reason: reason})
			}
		}

		if !isBlamed {
			others = append(others, *placement)
		}
	}

	sort.SliceStable(blamed, func(i, j int) bool { return blamed[i].silence > blamed[j].silence })

	return blamed, others, nil
}

// agentCapabilities is what one agent last reported.
type agentCapabilities struct {
	set       []string
	described bool
}

// agentJudge says why chosen agents do not run their checks, reading each
// agent's capabilities once, and only for an agent that is online.
type agentJudge struct {
	service      *Service
	chosen       map[string]*models.Agent
	capabilities map[string]agentCapabilities
	now          time.Time
}

// reason returns why the check's agent does not run it, and the agent's name.
func (j *agentJudge) reason(ctx context.Context, check *staleCheck) (checkagent.Reason, string, error) {
	agent := j.chosen[*check.agentUID]
	if agent == nil {
		return checkagent.ReasonDeleted, *check.agentUID, nil
	}

	subject := &checkagent.Subject{CheckType: check.checkType, Sealed: check.sealed}

	if checkagent.Status(agent, j.now) == checkagent.StatusOnline {
		reported, ok := j.capabilities[agent.UID]
		if !ok {
			set, described, err := checkagent.Capabilities(ctx, j.service.db, agent)
			if err != nil {
				return checkagent.ReasonNone, "", err
			}

			reported = agentCapabilities{set: set, described: described}
			j.capabilities[agent.UID] = reported
		}

		subject.Capabilities, subject.Described = reported.set, reported.described
	}

	return checkagent.WhyNotRun(agent, j.now, subject), agent.Name, nil
}

// chosenAgentAnomaly folds the stale checks their chosen agent explains into
// ONE info anomaly, each line with its cause.
func chosenAgentAnomaly(blamed []blamedCheck) Anomaly {
	shown := blamed
	if len(shown) > staleChecksReported {
		shown = shown[:staleChecksReported]
	}

	details := make([]string, 0, len(shown)+1)

	for i := range shown {
		details = append(details, fmt.Sprintf("- %s: the agent %q chosen for it %s",
			shown[i].ref, shown[i].agentName, chosenAgentCause(shown[i].reason, shown[i].checkType)))
	}

	if hidden := len(blamed) - len(shown); hidden > 0 {
		details = append(details, fmt.Sprintf("- and %d more", hidden))
	}

	headline := "This check has no data because the agent chosen for it does not run it."
	if len(blamed) > 1 {
		headline = "These checks have no data because the agent chosen for each does not run it."
	}

	return Anomaly{
		Detector: DetectorStaleChecks,
		Subject:  SubjectStaleChecksChosenAgent,
		Severity: SeverityInfo,
		Headline: headline,
		Detail:   strings.Join(details, "\n"),
		Remediation: "the organization fixes it on the check: choose another agent, or go through " +
			"the relay of the location.",
		Count: len(blamed),
	}
}

// chosenAgentCause words a reason, to follow `the agent "x" chosen for it`.
func chosenAgentCause(reason checkagent.Reason, checkType string) string {
	switch reason {
	case checkagent.ReasonCannotRunType:
		return "cannot run " + checkType + " checks"
	case checkagent.ReasonNoICMP:
		return "cannot send ICMP pings"
	case checkagent.ReasonCannotReadSecrets:
		return "cannot read its secrets"
	case checkagent.ReasonDeleted, checkagent.ReasonRevoked, checkagent.ReasonOffline, checkagent.ReasonNone:
	}

	// The agent's state: deleted, revoked or offline.
	return "is " + string(reason)
}

// rateLimitedOrgs has one line per org of the stale checks whose runs the
// per-org rate cap skipped today: a likely reason for the silence. It covers
// the first staleChecksReported such orgs, longest-silent check first, like the
// checks the digest names. Best-effort: a failed read only loses the reason.
func (s *Service) rateLimitedOrgs(ctx context.Context, stale []staleCheck) []string {
	if s.checkRates == nil {
		return nil
	}

	seen := make(map[string]struct{}, len(stale))
	lines := make([]string, 0, staleChecksReported)

	for i := range stale {
		check := &stale[i]
		if _, ok := seen[check.orgUID]; ok {
			continue
		}

		seen[check.orgUID] = struct{}{}

		rate, err := s.checkRates.ChecksPerMinuteStatus(ctx, check.orgUID)
		if err != nil {
			slog.WarnContext(ctx, "Failed to read the check rate of an org with stale checks",
				"org_uid", check.orgUID, "error", err)

			continue
		}

		if rate.SkippedToday == 0 || rate.Limit == nil {
			continue
		}

		lines = append(lines, fmt.Sprintf(
			"- org %s is rate limited: %d runs skipped today (UTC), %.1f checks/min scheduled for a cap of %d",
			check.orgSlug, rate.SkippedToday, rate.Demand, *rate.Limit))

		if len(lines) == staleChecksReported {
			break
		}
	}

	return lines
}

// awakeRegions indexes a RegionHealth report: for every region with an awake
// worker (cloud: slug; private: `<org slug>/<slug>`), how long a check may have
// been silent there without it being a platform bug
// (RegionHealthRow.AwakeIdleAllowance, 0 for a region without idle windows). A
// region missing from the map is unserved: nothing is running it right now, and
// its stale checks are explained however long they have been silent. The key ""
// stands for any-region jobs: claimable by every cloud worker, they are
// unserved only when all the cloud regions are, and get the shortest allowance.
//
// "Nothing running" is wider than the dark-region detector's "dark": it also
// covers a region whose live workers are all asleep within the idle window
// they declared (LiveWorkers > 0, AwakeWorkers == 0), such as a dozing phone
// agent. Its checks going stale is the agent sleeping as announced, not a
// platform bug (issue #1395). Past that window the region is dark and the
// dark-region detector reports it.
//
// The allowance covers the same agent once it is back: it counts as awake from
// its first frame, before it had a chance to run the checks it slept through.
func awakeRegions(report *checks.RegionHealthReport) map[string]time.Duration {
	awake := make(map[string]time.Duration, len(report.Regions))

	for i := range report.Regions {
		row := &report.Regions[i]
		if row.AwakeWorkers == 0 {
			continue
		}

		awake[darkRegionSubject(row)] = row.AwakeIdleAllowance

		if row.Organization == "" {
			if shortest, ok := awake[""]; !ok || row.AwakeIdleAllowance < shortest {
				awake[""] = row.AwakeIdleAllowance
			}
		}
	}

	return awake
}

// placementKey is how a check_jobs region is keyed against the report.
func placementKey(placement *models.StaleCheckPlacement) string {
	if regions.IsPrivateRegion(placement.Region) {
		return placement.OrganizationSlug + "/" + placement.Region
	}

	return placement.Region
}

// newStaleCheck reads a check from one of its placements, without its regions.
func newStaleCheck(placement *models.StaleCheckPlacement, now time.Time) staleCheck {
	silentAt := placement.CreatedAt
	if placement.LastResultAt != nil {
		silentAt = *placement.LastResultAt
	}

	return staleCheck{
		ref:       placementReference(placement),
		orgUID:    placement.OrganizationUID,
		orgSlug:   placement.OrganizationSlug,
		silentAt:  silentAt,
		silence:   now.Sub(silentAt),
		agentUID:  placement.AgentUID,
		checkType: placement.CheckType,
		sealed:    placement.ConfigSealed,
	}
}

// unexplainedStaleChecks keeps the stale checks with at least one placement
// region that is awake (neither dark nor asleep) and that they have been silent
// in for longer than its idle windows allow, longest-silent first.
func unexplainedStaleChecks(
	placements []models.StaleCheckPlacement, report *checks.RegionHealthReport, now time.Time,
) []staleCheck {
	awake := awakeRegions(report)

	type entry struct {
		check     staleCheck
		explained bool
	}

	byCheck := make(map[string]*entry, len(placements))
	order := make([]string, 0, len(placements))

	for i := range placements {
		placement := &placements[i]

		current, ok := byCheck[placement.CheckUID]
		if !ok {
			current = &entry{check: newStaleCheck(placement, now), explained: true}
			byCheck[placement.CheckUID] = current
			order = append(order, placement.CheckUID)
		}

		label := placement.Region

		switch {
		case label == "":
			label = "any region"
		case regions.IsPrivateRegion(label):
			label = fmt.Sprintf("%s (private, served by org %s's agent)", label, placement.OrganizationSlug)
		}

		current.check.regions = append(current.check.regions, label)

		// Judged at the report's own instant: that is when the region was awake.
		silence := report.GeneratedAt.Sub(current.check.silentAt)

		if allowance, ok := awake[placementKey(placement)]; ok && (allowance == 0 || silence > allowance) {
			current.explained = false
		}
	}

	out := make([]staleCheck, 0, len(order))

	for _, uid := range order {
		if current := byCheck[uid]; !current.explained {
			out = append(out, current.check)
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].silence > out[j].silence })

	return out
}

// placementReference names a stale check the way a human refers to it:
// `<org>/<slug>`, falling back to the name.
func placementReference(placement *models.StaleCheckPlacement) string {
	name := "(unnamed check)"

	switch {
	case placement.CheckSlug != nil && *placement.CheckSlug != "":
		name = *placement.CheckSlug
	case placement.CheckName != nil && *placement.CheckName != "":
		name = *placement.CheckName
	}

	return placement.OrganizationSlug + "/" + name
}

// staleChecksAnomaly folds every unexplained stale check into ONE anomaly.
func staleChecksAnomaly(stale []staleCheck, cfg *Config) Anomaly {
	severity := SeverityWarning
	if len(stale) >= cfg.StaleChecksCriticalCount {
		severity = SeverityCritical
	}

	shown := stale
	if len(shown) > staleChecksReported {
		shown = shown[:staleChecksReported]
	}

	details := make([]string, 0, len(shown)+1)

	for i := range shown {
		details = append(details, fmt.Sprintf("- %s, in %s: last result %s, %s ago",
			shown[i].ref, strings.Join(shown[i].regions, ", "),
			shown[i].silentAt.UTC().Format("15:04 UTC"), roundDuration(shown[i].silence)))
	}

	if hidden := len(stale) - len(shown); hidden > 0 {
		details = append(details, fmt.Sprintf("- and %d more", hidden))
	}

	return Anomaly{
		Detector: DetectorStaleChecks,
		Subject:  SubjectStaleChecks,
		Severity: severity,
		Headline: staleChecksHeadline(len(stale)),
		Detail:   strings.Join(details, "\n"),
		Remediation: "find why the scheduler skips the check: its check_jobs row (scheduled_at, lease_expires_at), " +
			"rate limiting, and the logs of the worker or agent serving the region.",
		Count: len(stale),
	}
}

// staleChecksHeadline says what happened in plain words, singular or plural.
func staleChecksHeadline(count int) string {
	if count == 1 {
		return "This check stopped producing results (\"No data\"), yet its region is up: a worker or agent " +
			"there is awake. Not a region outage, so SolidPing itself stopped running it."
	}

	return "These checks stopped producing results (\"No data\"), yet their region is up: a worker or agent " +
		"there is awake. Not a region outage, so SolidPing itself stopped running them."
}
