package monitoringcoverage

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/escalationcoverage"
	"github.com/fclairamb/solidping/server/internal/oncall"
)

// GapKind names why a policy step may reach nobody.
type GapKind string

const (
	// GapNoSteps means the policy has no step.
	GapNoSteps GapKind = "no_steps"
	// GapEmptyStep means a step has no target.
	GapEmptyStep GapKind = "empty_step"
	// GapUserGone means a user target is deleted or no longer a member.
	GapUserGone GapKind = "user_gone"
	// GapScheduleGone means a schedule target is deleted.
	GapScheduleGone GapKind = "schedule_gone"
	// GapScheduleEmpty means a schedule's roster has no live member.
	GapScheduleEmpty GapKind = "schedule_empty"
	// GapScheduleNotStarted means a schedule starts in the future.
	GapScheduleNotStarted GapKind = "schedule_not_started"
	// GapScheduleOffHours means the hours of a schedule, and of the ones that
	// take over from it, leave time without anybody on call. It is information:
	// a choice, not a mistake, so it is not counted as a gap.
	GapScheduleOffHours GapKind = "schedule_off_hours"
	// GapIntegrationOff means a connection target is deleted or disabled.
	GapIntegrationOff GapKind = "integration_off"
	// GapSeveritySkipsPeople means the step's severity has no person channel,
	// so its person targets are skipped.
	GapSeveritySkipsPeople GapKind = "severity_skips_people"
)

// Gap is one finding on a policy. Step is 1-based; 0 for policy-wide gaps.
type Gap struct {
	Step   int     `json:"step"`
	Kind   GapKind `json:"kind"`
	Detail string  `json:"detail"`
}

// IsInformation tells whether the finding is a choice worth knowing rather
// than a gap: it is shown, never counted.
func (g *Gap) IsInformation() bool {
	return g.Kind == GapScheduleOffHours
}

// PolicyUsage says what uses a policy directly.
type PolicyUsage struct {
	Checks     int  `json:"checks"`
	Groups     int  `json:"groups"`
	OrgDefault bool `json:"orgDefault"`
}

// PolicyCoverage is the coverage of one live escalation policy.
type PolicyCoverage struct {
	PolicyUID string `json:"policyUid"`
	Name      string `json:"name"`
	// ReachesPerson is true when at least one step reaches a live member.
	ReachesPerson bool `json:"reachesPerson"`
	// ReachesAnyone is true when a step reaches a person or an enabled integration.
	ReachesAnyone bool        `json:"reachesAnyone"`
	Gaps          []Gap       `json:"gaps"`
	UsedBy        PolicyUsage `json:"usedBy"`
	Unused        bool        `json:"unused"`
}

// policyCoverage evaluates every live policy, sorted by name.
func (d *orgData) policyCoverage(now time.Time) []PolicyCoverage {
	usage := d.policyUsage()
	out := make([]PolicyCoverage, 0, len(d.esc.Policies))

	for _, policy := range d.esc.Policies {
		row := PolicyCoverage{
			PolicyUID: policy.UID, Name: policy.Name, Gaps: []Gap{}, UsedBy: usage[policy.UID],
		}
		row.Unused = row.UsedBy.Checks == 0 && row.UsedBy.Groups == 0 && !row.UsedBy.OrgDefault

		steps := d.esc.Steps[policy.UID]
		if len(steps) == 0 {
			row.Gaps = append(row.Gaps, Gap{Kind: GapNoSteps, Detail: "the policy has no step"})
		}

		for i, step := range steps {
			result := d.evaluateStep(step, i+1, now)
			row.Gaps = append(row.Gaps, result.gaps...)
			row.ReachesPerson = row.ReachesPerson || result.person
			row.ReachesAnyone = row.ReachesAnyone || result.person || result.integration
		}

		out = append(out, row)
	}

	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})

	return out
}

func (d *orgData) policyUsage() map[string]PolicyUsage {
	usage := map[string]PolicyUsage{}

	for _, check := range d.checks {
		if check.EscalationPolicyUID != nil {
			entry := usage[*check.EscalationPolicyUID]
			entry.Checks++
			usage[*check.EscalationPolicyUID] = entry
		}
	}

	for _, group := range d.groups {
		if group.EscalationPolicyUID != nil {
			entry := usage[*group.EscalationPolicyUID]
			entry.Groups++
			usage[*group.EscalationPolicyUID] = entry
		}
	}

	if uid := d.esc.DefaultPolicyUID(); uid != "" {
		entry := usage[uid]
		entry.OrgDefault = true
		usage[uid] = entry
	}

	return usage
}

type stepResult struct {
	gaps        []Gap
	person      bool
	integration bool
}

// evaluateStep mirrors the escalation step job's fan-out
// (jobtypes.EscalationStepJobRun.fanOutWithSeverity) on loaded data.
func (d *orgData) evaluateStep(step *models.EscalationPolicyStep, number int, now time.Time) stepResult {
	result := stepResult{}
	targets := d.esc.Targets[step.UID]

	if len(targets) == 0 {
		result.gaps = append(result.gaps, Gap{Step: number, Kind: GapEmptyStep, Detail: "the step has no target"})

		return result
	}

	filter := d.severityFilter(step)
	peopleAllowed := escalationcoverage.SeverityAllowsPersonTargets(filter)
	skippedPeople := false

	for _, target := range targets {
		gaps, reached := d.evaluateTarget(target, now)
		for i := range gaps {
			gaps[i].Step = number
		}

		result.gaps = append(result.gaps, gaps...)

		if target.TargetType == models.EscalationTargetConnection {
			result.integration = result.integration || (reached && d.connectionPassesSeverity(target, filter))

			continue
		}

		if !peopleAllowed {
			skippedPeople = true

			continue
		}

		result.person = result.person || reached
	}

	if skippedPeople {
		result.gaps = append(result.gaps, Gap{
			Step: number, Kind: GapSeveritySkipsPeople,
			Detail: "severity " + d.severities[*step.SeverityUID].Name + " has no person channel",
		})
	}

	return result
}

// severityFilter is the channel set of the step's severity, or nil when it has
// none (or it is deleted: the job then fires without a filter too).
func (d *orgData) severityFilter(step *models.EscalationPolicyStep) map[string]bool {
	if step.SeverityUID == nil || *step.SeverityUID == "" {
		return nil
	}

	severity := d.severities[*step.SeverityUID]
	if severity == nil {
		return nil
	}

	filter := map[string]bool{}
	for _, channel := range severity.ChannelList() {
		filter[channel] = true
	}

	return filter
}

// connectionPassesSeverity mirrors connectionPassesSeverityFilter of the job.
func (d *orgData) connectionPassesSeverity(target *models.EscalationPolicyTarget, filter map[string]bool) bool {
	if filter == nil {
		return true
	}

	integration := d.integrations[*target.TargetUID]

	if caps := models.CapabilitiesFor(integration.Type); caps.CanSendSMS || caps.CanPlaceCall {
		return (caps.CanSendSMS && filter["sms"]) || (caps.CanPlaceCall && filter["voice"])
	}

	return filter[string(integration.Type)]
}

// evaluateTarget says whether a target reaches someone, ignoring severity, and
// returns the gaps it shows.
func (d *orgData) evaluateTarget(target *models.EscalationPolicyTarget, now time.Time) ([]Gap, bool) {
	uid := ""
	if target.TargetUID != nil {
		uid = *target.TargetUID
	}

	switch target.TargetType {
	case models.EscalationTargetUser:
		if d.liveMembers[uid] == nil {
			return []Gap{{Kind: GapUserGone, Detail: "user " + uid + " is deleted or no longer a member"}}, false
		}

		return nil, true
	case models.EscalationTargetAllAdmins:
		for _, member := range d.liveMembers {
			if member.Role.AtLeast(models.MemberRoleAdmin) {
				return nil, true
			}
		}

		return nil, false
	case models.EscalationTargetSchedule:
		return d.evaluateSchedule(uid, now)
	case models.EscalationTargetConnection:
		integration := d.integrations[uid]
		if integration == nil || !integration.Enabled {
			return []Gap{{
				Kind: GapIntegrationOff, Detail: "integration " + d.integrationName(uid) + " is deleted or disabled",
			}}, false
		}

		return nil, true
	}

	return nil, false
}

// offHoursHorizon is how far the hours without anybody are looked for: long
// enough for a clock change to open a hole between two time zones.
const offHoursHorizon = 366 * 24 * time.Hour

// evaluateSchedule follows the schedules that take over outside the hours: the
// target reaches someone when one of them has a live member. A schedule that has
// not started answers nobody, and the next ones are not asked (oncall.Chain.At).
func (d *orgData) evaluateSchedule(uid string, now time.Time) ([]Gap, bool) {
	head := d.schedules[uid]
	if head == nil {
		return []Gap{{Kind: GapScheduleGone, Detail: "schedule " + uid + " is deleted"}}, false
	}

	// The lookup reads a map: it cannot fail.
	chain, missing, _ := oncall.Follow(head, func(uid string) (*models.OnCallSchedule, error) {
		return d.schedules[uid], nil
	})

	var gaps []Gap

	reached, blocked := false, false

	for _, schedule := range chain {
		if now.Before(schedule.StartAt) {
			blocked = true

			gaps = append(gaps, Gap{
				Kind:   GapScheduleNotStarted,
				Detail: "schedule " + schedule.Name + " starts " + schedule.StartAt.UTC().Format(time.RFC3339),
			})

			continue
		}

		if !d.hasLiveMember(schedule.UID) {
			gaps = append(gaps, Gap{Kind: GapScheduleEmpty, Detail: "schedule " + schedule.Name + " has no live member"})

			continue
		}

		reached = reached || !blocked
	}

	last := chain[len(chain)-1]
	if missing {
		return append(gaps, Gap{
			Kind: GapScheduleGone, Detail: "the schedule that takes over from " + last.Name + " is deleted",
		}), reached
	}

	if at, found, err := oncall.FirstGap(chain, now, now.Add(offHoursHorizon)); err == nil && found {
		gaps = append(gaps, Gap{
			Kind: GapScheduleOffHours,
			Detail: "schedule " + head.Name + " has nobody on call outside its hours, for example at " +
				at.UTC().Format(time.RFC3339) + ": the page waits",
		})
	}

	return gaps, reached
}

func (d *orgData) hasLiveMember(scheduleUID string) bool {
	return slices.ContainsFunc(d.esc.Rosters[scheduleUID], func(userUID string) bool {
		return d.liveMembers[userUID] != nil
	})
}

// HasGap tells whether a policy has a gap that is not mere information.
func (p *PolicyCoverage) HasGap() bool {
	return slices.ContainsFunc(p.Gaps, func(gap Gap) bool { return !gap.IsInformation() })
}

func (d *orgData) integrationName(uid string) string {
	if integration := d.integrations[uid]; integration != nil {
		return integration.Name
	}

	return uid
}
