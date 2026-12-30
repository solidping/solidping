package checkworker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	plconfig "github.com/fclairamb/solidping/server/internal/checkers/checkprivatelocation/config"
	"github.com/fclairamb/solidping/server/internal/checkworker/backend"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// Output keys of a private-location evaluation row (spec 2026-09-25-05).
const (
	outputKeyRegion               = "region"
	outputKeyAgentsTotal          = "agentsTotal"
	outputKeyAgentsOnline         = "agentsOnline"
	outputKeyOfflineAgents        = "offlineAgents"
	outputKeyDependentAgents      = "dependentAgents"
	outputKeyLastSeenAt           = "lastSeenAt"
	outputKeyLastDisconnectAt     = "lastDisconnectAt"
	outputKeyLastDisconnectReason = "lastDisconnectReason"
	outputKeyLastDisconnectAgent  = "lastDisconnectAgent"
	outputKeyLastDisconnectEvent  = "lastDisconnectEventUid"
	offlineAgentKeyName           = "name"
	offlineAgentKeyLastSeenAt     = "lastSeenAt"
	dependentAgentKeyStatus       = "status"
	dependentAgentKeyOnlyCheck    = "checks"
)

// errPrivateLocationNotEvaluable is returned when a private-location job
// reaches a backend with no database access (a deported agent). Only the jobs
// node can tell whether a location's agents are connected.
var errPrivateLocationNotEvaluable = errors.New(
	"private-location checks are evaluated by the jobs node, not by a check worker or agent")

// privateLocationVerdict evaluates a private-location liveness monitor. It is
// dispatched from passiveVerdict by check type, so it runs inside the same
// jobs-node PassiveEvaluator loop as heartbeat and email (spec 2026-09-25-04)
// and inherits its lease, schedule and result pipeline.
//
// grace=true means "no active agent was ever enrolled and the monitor never
// produced a result": write nothing, the check stays `created`, no incident.
func privateLocationVerdict(
	ctx context.Context, workerBackend backend.WorkerBackend, checkJob *models.CheckJob, now time.Time,
) (checkerdef.Status, map[string]any, bool, error) {
	reader, ok := workerBackend.(backend.PrivateLocationReader)
	if !ok {
		return 0, nil, false, errPrivateLocationNotEvaluable
	}

	region := privateLocationRegion(checkJob)

	agents, err := reader.PrivateLocationAgents(ctx, checkJob.OrganizationUID, region)
	if err != nil {
		return 0, nil, false, fmt.Errorf("failed to list the location's agents: %w", err)
	}

	dependents, err := reader.PrivateLocationDependents(ctx, checkJob.OrganizationUID, region)
	if err != nil {
		return 0, nil, false, fmt.Errorf("failed to count the checks of the location's agents: %w", err)
	}

	everEvaluated := checkJob.Check != nil && checkJob.Check.LastResultAt != nil

	status, output, grace := privateLocationEvaluation(region, agents, dependents, everEvaluated, now)
	if grace {
		return 0, nil, true, nil
	}

	// With other agents online the message already names the agents that are
	// away, and the last disconnect may be another one's.
	if status == checkerdef.StatusDown && output[outputKeyAgentsOnline] == 0 {
		// Best effort: the verdict stands without it.
		if event, evErr := reader.LastAgentDisconnect(ctx, checkJob.OrganizationUID, region); evErr == nil && event != nil {
			attachLastDisconnect(output, event, now)
		}
	}

	return status, output, false, nil
}

// privateLocationRegion reads the watched region off the job's config.
func privateLocationRegion(checkJob *models.CheckJob) string {
	if checkJob.Config == nil {
		return ""
	}

	region, _ := checkJob.Config[plconfig.ConfigKeyRegion].(string)

	return region
}

// privateLocationEvaluation is the verdict table of spec 2026-09-25-05 §1, a
// pure function of the location's agents. Liveness is regions.IsAgentLive —
// the rule region health uses (spec 2026-09-25-01) — never a second copy.
//
//   - every active agent live            -> Up      "2 agents connected"
//   - some active agents live, some not  -> Warning "1 of 2 agents offline: office-2 last seen 13:41 UTC"
//   - an agent offline, revoked or deleted that enabled checks only run on
//     (spec 2026-12-28-01)             -> Down    "umbrel offline since 13:41 UTC: 10 checks only run on it"
//   - no active agent live               -> Down    "No agent connected since 13:41 UTC"
//   - no active agent, never evaluated   -> grace   (created, no incident)
//
// "Never evaluated" is what makes the last row mean "not enrolled YET": once
// the monitor has produced a result, losing every agent (revoked, purged) is
// an outage of the location, not a fresh location waiting for its first
// agent.
func privateLocationEvaluation(
	region string, agents []*models.Agent, dependents []checkagent.Dependent, everEvaluated bool, now time.Time,
) (checkerdef.Status, map[string]any, bool) {
	active, offline, lastSeen := tallyLocationAgents(agents, now)
	away := awayDependents(dependents, now)

	if len(active) == 0 && len(away) == 0 && !everEvaluated {
		return 0, nil, true
	}

	online := len(active) - len(offline)

	output := map[string]any{
		outputKeyEvaluation:   true,
		outputKeyRegion:       region,
		outputKeyAgentsTotal:  len(active),
		outputKeyAgentsOnline: online,
	}

	if lastSeen != nil {
		output[outputKeyLastSeenAt] = lastSeen.UTC().Format(time.RFC3339)
	}

	if len(away) > 0 {
		output[outputKeyDependentAgents] = dependentAgentsOutput(away, now)
	}

	if len(offline) > 0 {
		output[outputKeyOfflineAgents] = offlineAgentsOutput(offline)
	}

	switch {
	case online > 0 && len(away) > 0:
		output[outputKeyMessage] = awayDependentsPhrase(away, now)

		return checkerdef.StatusDown, output, false

	case len(active) > 0 && online == len(active):
		output[outputKeyMessage] = agentsConnectedMessage(online)

		return checkerdef.StatusUp, output, false

	case online > 0:
		output[outputKeyMessage] = fmt.Sprintf("%d of %d agents offline: %s",
			len(offline), len(active), offlineAgentsPhrase(offline, now))

		return checkerdef.StatusWarning, output, false

	default:
		output[outputKeyMessage] = noAgentMessage(lastSeen, away, now)

		return checkerdef.StatusDown, output, false
	}
}

// noAgentMessage says since when no agent of the location is connected, and
// which checks only run on one of them.
func noAgentMessage(lastSeen *time.Time, away []checkagent.Dependent, now time.Time) string {
	message := "No agent connected"
	if lastSeen != nil {
		message += " since " + formatSeenAt(*lastSeen, now)
	}

	if len(away) > 0 {
		message += ": " + onlyRunOnPhrase(away)
	}

	return message
}

// tallyLocationAgents splits a location's agents into the active ones and,
// among them, the offline ones, and returns the newest last_seen_at of any
// agent bound to the location (revoked included, as region health does).
func tallyLocationAgents(
	agents []*models.Agent, now time.Time,
) ([]*models.Agent, []*models.Agent, *time.Time) {
	var (
		active   []*models.Agent
		offline  []*models.Agent
		lastSeen *time.Time
	)

	for _, agent := range agents {
		if agent.LastSeenAt != nil && (lastSeen == nil || agent.LastSeenAt.After(*lastSeen)) {
			lastSeen = agent.LastSeenAt
		}

		if agent.Status != models.AgentStatusActive {
			continue
		}

		active = append(active, agent)

		if !regions.IsAgentLive(agent.Status, agent.LastSeenAt, agent.MaxIdleSeconds(), now) {
			offline = append(offline, agent)
		}
	}

	return active, offline, lastSeen
}

// awayDependents keeps the agents that enabled checks only run on and that
// are not online.
func awayDependents(dependents []checkagent.Dependent, now time.Time) []checkagent.Dependent {
	return slices.DeleteFunc(slices.Clone(dependents), func(dependent checkagent.Dependent) bool {
		return checkagent.Status(dependent.Agent, now) == checkagent.StatusOnline
	})
}

// awayDependentsPhrase says which agents are away and how many checks depend
// on each: "umbrel offline since 13:41 UTC: 10 checks only run on it". It
// never names the checks.
func awayDependentsPhrase(away []checkagent.Dependent, now time.Time) string {
	parts := make([]string, 0, len(away))

	for _, dependent := range away {
		agent := dependent.Agent

		var state string

		switch status := checkagent.Status(agent, now); {
		case status != checkagent.StatusOffline:
			state = "was " + status
		case agent.LastSeenAt == nil:
			state = "never connected"
		default:
			state = "offline since " + formatSeenAt(*agent.LastSeenAt, now)
		}

		parts = append(parts, fmt.Sprintf("%s %s: %s it", agent.Name, state, checksOnlyRunOn(dependent.Checks)))
	}

	return strings.Join(parts, "; ")
}

// onlyRunOnPhrase is the count half alone, when no agent is left:
// "10 checks only run on umbrel, 1 check only runs on nas".
func onlyRunOnPhrase(away []checkagent.Dependent) string {
	parts := make([]string, 0, len(away))
	for _, dependent := range away {
		parts = append(parts, checksOnlyRunOn(dependent.Checks)+" "+dependent.Agent.Name)
	}

	return strings.Join(parts, ", ")
}

func checksOnlyRunOn(count int) string {
	if count == 1 {
		return "1 check only runs on"
	}

	return fmt.Sprintf("%d checks only run on", count)
}

// dependentAgentsOutput is the structured list of awayDependentsPhrase.
func dependentAgentsOutput(away []checkagent.Dependent, now time.Time) []map[string]any {
	out := make([]map[string]any, 0, len(away))
	for _, dependent := range away {
		out = append(out, map[string]any{
			offlineAgentKeyName:        dependent.Agent.Name,
			dependentAgentKeyStatus:    checkagent.Status(dependent.Agent, now),
			dependentAgentKeyOnlyCheck: dependent.Checks,
		})
	}

	return out
}

// agentsConnectedMessage is the Up message: "1 agent connected" / "2 agents
// connected".
func agentsConnectedMessage(count int) string {
	if count == 1 {
		return "1 agent connected"
	}

	return fmt.Sprintf("%d agents connected", count)
}

// offlineAgentsPhrase names the stale agents, oldest-seen first:
// "office-2 last seen 13:41 UTC, office-3 never seen".
func offlineAgentsPhrase(offline []*models.Agent, now time.Time) string {
	sorted := sortedOffline(offline)
	parts := make([]string, 0, len(sorted))

	for _, agent := range sorted {
		if agent.LastSeenAt == nil {
			parts = append(parts, agent.Name+" never seen")

			continue
		}

		parts = append(parts, agent.Name+" last seen "+formatSeenAt(*agent.LastSeenAt, now))
	}

	return strings.Join(parts, ", ")
}

// offlineAgentsOutput is the structured list of stale agents.
func offlineAgentsOutput(offline []*models.Agent) []map[string]any {
	sorted := sortedOffline(offline)
	out := make([]map[string]any, 0, len(sorted))

	for _, agent := range sorted {
		entry := map[string]any{offlineAgentKeyName: agent.Name}
		if agent.LastSeenAt != nil {
			entry[offlineAgentKeyLastSeenAt] = agent.LastSeenAt.UTC().Format(time.RFC3339)
		}

		out = append(out, entry)
	}

	return out
}

// sortedOffline orders stale agents by name, for a stable message.
func sortedOffline(offline []*models.Agent) []*models.Agent {
	sorted := append([]*models.Agent(nil), offline...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	return sorted
}

// formatSeenAt renders a last-seen instant the way the monitor's messages
// quote it: "13:41 UTC" today, "2026-09-24 13:41 UTC" on an earlier day (a
// bare time of day would read as today's).
func formatSeenAt(seen, now time.Time) string {
	seen = seen.UTC()
	now = now.UTC()

	if seen.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return seen.Format("15:04") + " UTC"
	}

	return seen.Format("2006-01-02 15:04") + " UTC"
}

// disconnectReasonLabels words the recorded disconnect reasons for the
// monitor's message.
//
//nolint:gochecknoglobals // static lookup table
var disconnectReasonLabels = map[string]string{
	models.AgentDisconnectReasonPingTimeout:    "ping timeout",
	models.AgentDisconnectReasonRevoked:        "revoked",
	models.AgentDisconnectReasonServerShutdown: "server shutdown",
	models.AgentDisconnectReasonReplaced:       "replaced by a newer connection",
	models.AgentDisconnectReasonError:          "error",
}

// attachLastDisconnect links a Down evaluation to the location's last
// recorded disconnect (spec 2026-09-25-05 §3).
func attachLastDisconnect(output map[string]any, event *models.Event, now time.Time) {
	reason, _ := event.Payload[models.AgentEventPayloadReason].(string)
	if reason == "" {
		return
	}

	output[outputKeyLastDisconnectReason] = reason
	output[outputKeyLastDisconnectAt] = event.CreatedAt.UTC().Format(time.RFC3339)
	output[outputKeyLastDisconnectEvent] = event.UID

	if name, _ := event.Payload[audit.PayloadKeyTargetName].(string); name != "" {
		output[outputKeyLastDisconnectAgent] = name
	}

	label := disconnectReasonLabels[reason]
	if label == "" {
		label = reason
	}

	if message, ok := output[outputKeyMessage].(string); ok {
		output[outputKeyMessage] = fmt.Sprintf("%s (last disconnect: %s at %s)",
			message, label, formatSeenAt(event.CreatedAt, now))
	}
}
