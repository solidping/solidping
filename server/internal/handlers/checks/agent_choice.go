package checks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/regions"
)

// The one agent a check of a private location runs on (spec 2026-12-28-01).

// fieldAgentUID is the wire name of the setting.
const fieldAgentUID = "agentUid"

// CodeInvalidAgent is an agentUid the check cannot run on.
const CodeInvalidAgent = "INVALID_AGENT"

// The rules behind CodeInvalidAgent.
const (
	AgentRuleType    = "type"
	AgentRuleRegions = "regions"
	AgentRuleUnknown = "unknown"
	AgentRuleRevoked = "revoked"
	AgentRuleRegion  = "region"
)

// Warnings on agentUid. None of them blocks a save.
const (
	// CodeAgentChoiceSuggested: the check looks at the agent's own machine,
	// and several agents may run it.
	CodeAgentChoiceSuggested = "AGENT_CHOICE_SUGGESTED"
	// CodeAgentCannotRunType: the chosen agent does not run this check type.
	CodeAgentCannotRunType = "AGENT_CANNOT_RUN_TYPE"
	// CodeAgentNoICMP: the chosen agent cannot open an ICMP socket.
	CodeAgentNoICMP = "AGENT_NO_ICMP"
	// CodeAgentCannotReadSecrets: the check's secrets are not sealed to it yet.
	CodeAgentCannotReadSecrets = "AGENT_CANNOT_READ_SECRETS"
	// CodeAgentNotMonitored: the location's monitor is off, so nobody is
	// alerted when the agent goes offline.
	CodeAgentNotMonitored = "AGENT_NOT_MONITORED"
)

// OptionalString is a nullable string a PATCH can set, clear or leave alone:
// OptionalInt for a string.
type OptionalString struct {
	// Set is true when the field was present in the request, null included.
	Set bool
	// Value is the string, nil for an explicit null.
	Value *string
}

// UnmarshalJSON records that the field was present.
func (o *OptionalString) UnmarshalJSON(data []byte) error {
	o.Set = true
	o.Value = nil

	return json.Unmarshal(data, &o.Value)
}

// MarshalJSON renders the value, or null.
func (o OptionalString) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Value)
}

// IsZero reports an absent field, so `omitzero` drops it on marshal.
func (o OptionalString) IsZero() bool {
	return !o.Set
}

// AgentChoiceError refuses an agentUid. Rule is machine-readable.
type AgentChoiceError struct {
	Rule    string
	Message string
}

func (e *AgentChoiceError) Error() string {
	return e.Message
}

// CheckAgent is the agent a check runs on, on responses. Read-only.
type CheckAgent struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
	// Status is online, offline, revoked or deleted.
	Status string `json:"status"`
}

// chosenAgentUID is the uid a request names; nil for null, absent or "".
func chosenAgentUID(value *string) *string {
	if value == nil || *value == "" {
		return nil
	}

	uid := canonicalUID(*value)

	return &uid
}

// canonicalUID returns a uid in the form it is stored in: uuid.Parse also
// accepts `urn:uuid:` and braces, which a database refuses or never matches.
// Anything else is returned as is, to be refused by the lookup.
func canonicalUID(raw string) string {
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return raw
	}

	return parsed.String()
}

// parseAgentFilter reads the `?agentUid=` list filter: nil when absent. The uid
// is returned in its canonical form, the one stored.
func parseAgentFilter(raw string) (*string, *AgentChoiceError) {
	if raw == "" {
		return nil, nil
	}

	parsed, err := uuid.Parse(raw)
	if err != nil {
		return nil, &AgentChoiceError{Rule: AgentRuleUnknown, Message: "agentUid must be the uid of an agent"}
	}

	uid := parsed.String()

	return &uid, nil
}

// singlePrivateRegion returns the one private location a check runs in, or ""
// when it has no region, several, or a cloud one.
func singlePrivateRegion(checkRegions []string) string {
	if len(checkRegions) == 1 && regions.IsPrivateRegion(checkRegions[0]) {
		return checkRegions[0]
	}

	return ""
}

// validateCheckAgent holds a chosen agent to the rules of the setting: a type
// that runs on an agent, one private region, and an active agent of that
// location. Another organization's agent answers like one that does not exist.
func (s *Service) validateCheckAgent(
	ctx context.Context, orgUID, checkType, agentUID string, checkRegions []string,
) error {
	if checkerdef.CheckType(checkType).IsPassive() {
		return &AgentChoiceError{Rule: AgentRuleType, Message: "a " + checkType + " check does not run on an agent"}
	}

	region := singlePrivateRegion(checkRegions)
	if region == "" {
		return &AgentChoiceError{
			Rule: AgentRuleRegions, Message: "a check that runs on one agent has exactly one region, a private location",
		}
	}

	_, err := s.activeAgentIn(ctx, orgUID, agentUID, region)

	return err
}

// activeAgentIn returns an active agent of the organization enrolled in a
// private region, or an *AgentChoiceError.
func (s *Service) activeAgentIn(ctx context.Context, orgUID, agentUID, region string) (*models.Agent, error) {
	unknown := &AgentChoiceError{Rule: AgentRuleUnknown, Message: fmt.Sprintf("unknown agent %q", agentUID)}

	// Not a uid at all: Postgres would fail the query instead of finding none.
	if _, err := uuid.Parse(agentUID); err != nil {
		return nil, unknown
	}

	found, err := checkagent.Load(ctx, s.db.DB(), orgUID, []string{agentUID})
	if err != nil {
		return nil, err
	}

	agent := found[agentUID]

	switch {
	case agent == nil || agent.DeletedAt != nil:
		return nil, unknown
	case agent.Status != models.AgentStatusActive:
		return nil, &AgentChoiceError{Rule: AgentRuleRevoked, Message: fmt.Sprintf("agent %q is revoked", agent.Name)}
	case agent.Region != region:
		return nil, &AgentChoiceError{
			Rule:    AgentRuleRegion,
			Message: fmt.Sprintf("agent %q is in the location %s, not in %s", agent.Name, agent.Region, region),
		}
	}

	return agent, nil
}

// planCreateAgent validates the agent of a check to create.
func (s *Service) planCreateAgent(
	ctx context.Context, orgUID string, req *CreateCheckRequest, checkRegions []string,
) (*string, error) {
	agentUID := chosenAgentUID(req.AgentUID)
	if agentUID == nil {
		return nil, nil //nolint:nilnil // any agent of the location
	}

	if err := s.validateCheckAgent(ctx, orgUID, req.Type, *agentUID, checkRegions); err != nil {
		return nil, err
	}

	return agentUID, nil
}

// planUpdateAgent resolves the agent of a check after a PATCH. A request that
// touches neither the agent nor the regions is always fine, even when the
// stored agent was revoked or deleted since. A region change is held to the
// stored agent unless the request changes or clears it.
func (s *Service) planUpdateAgent(
	ctx context.Context, check *models.Check, template bool, requested OptionalString, before, after []string,
) (*string, error) {
	target := check.AgentUID
	if requested.Set {
		target = chosenAgentUID(requested.Value)
	}

	if target == nil || (optStrEqual(target, check.AgentUID) && sameRegionSet(before, after)) {
		return target, nil
	}

	if template {
		return nil, &AgentChoiceError{Rule: AgentRuleType, Message: "a template does not run, so it has no agent"}
	}

	if err := s.validateCheckAgent(ctx, check.OrganizationUID, check.Type, *target, after); err != nil {
		return nil, err
	}

	return target, nil
}

// planUpsertAgent is the dry run of applyAgentUpdate, and returns the regions
// the check would run in. A nil placement leaves them unchanged.
func (s *Service) planUpsertAgent(
	ctx context.Context, check *models.Check, requested OptionalString, placement *placementOutcome,
) ([]string, error) {
	after, jobRegions := check.Regions, check.JobRegions()
	if placement != nil {
		after, jobRegions = placement.regions, placement.regions
	}

	_, err := s.planUpdateAgent(
		ctx, check, isTemplateLabelsOf(ctx, s, check.UID), requested, check.Regions, after)

	return jobRegions, err
}

// applyAgentUpdate resolves the agent of a PATCH onto the update and the check.
func (s *Service) applyAgentUpdate(
	ctx context.Context, check *models.Check, template bool, requested OptionalString,
	regionsBefore []string, update *models.CheckUpdate,
) error {
	target, err := s.planUpdateAgent(ctx, check, template, requested, regionsBefore, check.Regions)
	if err != nil {
		return err
	}

	if optStrEqual(target, check.AgentUID) {
		return nil
	}

	update.AgentUID = target
	update.ClearAgentUID = target == nil
	check.AgentUID = target

	return nil
}

// loadAgents reads agents by uid for display, deleted ones included. Best
// effort: a failed read is logged and leaves the names out.
func (s *Service) loadAgents(ctx context.Context, orgUID string, uids []string) map[string]*models.Agent {
	found, err := checkagent.Load(ctx, s.db.DB(), orgUID, uids)
	if err != nil {
		slog.WarnContext(ctx, "Failed to load the agents of checks", "org_uid", orgUID, "error", err)
	}

	return found
}

// attachAgents fills the read-only agent object of responses, in one query.
func (s *Service) attachAgents(ctx context.Context, orgUID string, responses ...*CheckResponse) {
	uids := make([]string, 0, len(responses))

	for _, response := range responses {
		if response.AgentUID != nil && !slices.Contains(uids, *response.AgentUID) {
			uids = append(uids, *response.AgentUID)
		}
	}

	found := s.loadAgents(ctx, orgUID, uids)
	now := time.Now()

	for _, response := range responses {
		if response.AgentUID == nil {
			continue
		}

		response.Agent = &CheckAgent{UID: *response.AgentUID, Status: checkagent.StatusDeleted}

		if agent := found[*response.AgentUID]; agent != nil {
			response.Agent.Name = agent.Name
			response.Agent.Status = checkagent.Status(agent, now)
		}
	}
}

// agentCapabilities is checkagent.Capabilities for the advisory surfaces: a
// failed lookup reads as never reported.
func (s *Service) agentCapabilities(ctx context.Context, agent *models.Agent) ([]string, bool) {
	capabilities, described, err := checkagent.Capabilities(ctx, s.db, agent)
	if err != nil {
		return nil, false
	}

	return capabilities, described
}

// agentSubject is what the warnings on agentUid read.
type agentSubject struct {
	orgUID, checkType string
	config            map[string]any
	regions           []string
	agentUID          *string
	// sealed is the check's stored sealed blob, nil when it has none.
	sealed *string
}

// agentWarnings is the advisory half of the setting. Best effort: a failed
// lookup drops the warning, never the save.
func (s *Service) agentWarnings(ctx context.Context, subject *agentSubject) []base.ValidationErrorField {
	region := singlePrivateRegion(subject.regions)
	if region == "" {
		return nil
	}

	active, err := s.db.ListActiveAgentsByRegion(ctx, subject.orgUID, region)
	if err != nil {
		return nil
	}

	agentUID := chosenAgentUID(subject.agentUID)
	if agentUID == nil {
		if len(active) < 2 || !checkagent.LooksAtItsAgent(subject.checkType, subject.config) {
			return nil
		}

		return []base.ValidationErrorField{agentWarning(CodeAgentChoiceSuggested,
			"this check looks at the agent's own machine: choose the agent it runs on")}
	}

	index := slices.IndexFunc(active, func(agent *models.Agent) bool { return agent.UID == *agentUID })
	if index < 0 {
		return nil
	}

	agent := active[index]
	capabilities, described := s.agentCapabilities(ctx, agent)

	var warnings []base.ValidationErrorField

	for _, reason := range checkagent.CapabilityReasons(agent, &checkagent.Subject{
		CheckType: subject.checkType, Capabilities: capabilities, Described: described, Sealed: subject.sealed,
	}) {
		warnings = append(warnings, capabilityWarning(reason, agent.Name, subject.checkType))
	}

	monitors, err := s.privateLocationMonitors(ctx, subject.orgUID)
	if err == nil && (monitors[region] == nil || !monitors[region].Enabled) {
		warnings = append(warnings, agentWarning(CodeAgentNotMonitored, fmt.Sprintf(
			"nobody is alerted if agent %q goes offline: the monitor of its location is off", agent.Name)))
	}

	return warnings
}

// checkAgentWarnings is agentWarnings of a stored check.
func (s *Service) checkAgentWarnings(ctx context.Context, check *models.Check) []base.ValidationErrorField {
	return s.agentWarnings(ctx, &agentSubject{
		orgUID: check.OrganizationUID, checkType: check.Type, config: check.Config,
		regions: check.Regions, agentUID: check.AgentUID, sealed: check.ConfigSealed,
	})
}

// capabilityWarning words a reason of checkagent.CapabilityReasons.
func capabilityWarning(reason checkagent.Reason, name, checkType string) base.ValidationErrorField {
	switch reason {
	case checkagent.ReasonCannotRunType:
		return agentWarning(CodeAgentCannotRunType, fmt.Sprintf(
			"agent %q does not support the %s check type: the check will not run there", name, checkType))
	case checkagent.ReasonNoICMP:
		return agentWarning(CodeAgentNoICMP, fmt.Sprintf(
			"agent %q cannot send ICMP pings: the check will not run there", name))
	case checkagent.ReasonCannotReadSecrets, checkagent.ReasonNone, checkagent.ReasonDeleted,
		checkagent.ReasonRevoked, checkagent.ReasonOffline:
	}

	// The only capability reason left: a state is not one of them.
	return agentWarning(CodeAgentCannotReadSecrets, fmt.Sprintf(
		"agent %q cannot read this check's secrets yet: the check will not run until they are shared with it "+
			"or entered again", name))
}

func agentWarning(code, message string) base.ValidationErrorField {
	return base.ValidationErrorField{
		Name: fieldAgentUID, Message: message, Severity: base.SeverityWarning, Code: code,
	}
}

// validateAgentFindings is the agent half of the dry-run validation.
func (s *Service) validateAgentFindings(
	ctx context.Context, orgUID string, req *ValidateCheckRequest, config map[string]any,
	checkRegions []string, findings *validateFindings,
) {
	var stored *models.Check

	if req.ExcludeCheckUID != "" {
		if found, err := s.db.GetCheck(ctx, orgUID, req.ExcludeCheckUID); err == nil {
			stored = found
		}
	}

	agentUID := chosenAgentUID(req.AgentUID)
	// The agent the check already has is not held to the rules again.
	kept := stored != nil && optStrEqual(agentUID, stored.AgentUID) && sameRegionSet(stored.Regions, checkRegions)

	if agentUID != nil && !kept {
		err := s.validateCheckAgent(ctx, orgUID, req.Type, *agentUID, checkRegions)

		var choiceErr *AgentChoiceError
		if errors.As(err, &choiceErr) {
			findings.addErrorRule(fieldAgentUID, CodeInvalidAgent, choiceErr.Message, choiceErr.Rule)

			return
		}
	}

	subject := &agentSubject{
		orgUID: orgUID, checkType: req.Type, config: config, regions: checkRegions, agentUID: agentUID,
	}

	// Secrets typed again are sealed to every active agent on save.
	if stored != nil && len(secretKeysWithValues(req.Config, s.secretFieldsForType(ctx, orgUID, req.Type))) == 0 {
		subject.sealed = stored.ConfigSealed
	}

	findings.warnings = append(findings.warnings, s.agentWarnings(ctx, subject)...)
}

// resolveImportAgent turns the agent of a document entry into a uid of this
// organization: the uid when it is an active agent of the location, else the
// name when exactly one active agent of the location has it. Otherwise the
// entry fails: it never falls back to any agent silently.
func (s *Service) resolveImportAgent(ctx context.Context, orgUID string, item *importItem) error {
	entry := item.entry
	if entry.AgentUID == "" && entry.AgentName == "" {
		return nil
	}

	checkRegions := entry.Regions
	if _, existing := item.snapshot.lookup(entry.Slug); existing != nil && len(checkRegions) == 0 {
		checkRegions = existing.Regions
	}

	label := cmp.Or(entry.AgentName, entry.AgentUID)

	resolved, err := s.regions.ResolveRegionsForCheck(ctx, checkRegions, orgUID)
	if err != nil {
		return err
	}

	region := singlePrivateRegion(resolved)
	if region == "" {
		return &AgentChoiceError{Rule: AgentRuleRegions, Message: fmt.Sprintf(
			"the check runs on the agent %q, so it needs exactly one region, a private location", label)}
	}

	active, err := s.db.ListActiveAgentsByRegion(ctx, orgUID, region)
	if err != nil {
		return fmt.Errorf("list the agents of %s: %w", region, err)
	}

	match := func(agent *models.Agent) bool { return agent.UID == canonicalUID(entry.AgentUID) }
	if !slices.ContainsFunc(active, match) {
		match = func(agent *models.Agent) bool { return agent.Name == entry.AgentName }
	}

	named := slices.DeleteFunc(active, func(agent *models.Agent) bool { return !match(agent) })

	switch len(named) {
	case 1:
		entry.AgentUID, entry.AgentName = named[0].UID, named[0].Name

		return nil
	case 0:
		return &AgentChoiceError{Rule: AgentRuleUnknown, Message: fmt.Sprintf(
			"no active agent %q in the location %s", label, region)}
	default:
		return &AgentChoiceError{Rule: AgentRuleUnknown, Message: fmt.Sprintf(
			"%d active agents of the location %s are named %q: set agentUid", len(named), region, label)}
	}
}

// fillExportAgentNames writes the name next to the uid of each exported agent.
func (s *Service) fillExportAgentNames(ctx context.Context, orgUID string, exported []ExportCheck) {
	var uids []string

	for i := range exported {
		if uid := exported[i].AgentUID; uid != "" && !slices.Contains(uids, uid) {
			uids = append(uids, uid)
		}
	}

	found := s.loadAgents(ctx, orgUID, uids)

	for i := range exported {
		if agent := found[exported[i].AgentUID]; agent != nil {
			exported[i].AgentName = agent.Name
		}
	}
}
