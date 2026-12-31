---
model: opus
effort: high
pr: own
automerge: false
---

# Escalation policies accept targets from another organization

## Problem
Found by the security scan of 2026-12-31 (finding M5, reported by an earlier scan, checked again in the code today).

**Severity: Medium.** **Who can trigger it:** a member allowed to edit escalation policies, who knows the UID of a user, a schedule or a channel of another organization. UIDs are random, so they have to be obtained some other way: a former member has seen them.

`validateTarget` (`server/internal/handlers/escalationpolicies/service.go:543`) only checks that a UID is present. `rejectServiceAccountTargets` (`:525`) looks a user up without the organization, and says that an unknown one "stays accepted as before". Nothing else checks where the target lives, on create (`:88`) or on update (`:277`).

When the policy runs (`server/internal/jobs/jobtypes/job_escalation_step.go`):

- `pageUser` (`:526`) finds no route in this organization for a foreign user, and falls back to emailing the address of their account: somebody else's organization can send them alerts with a content it chooses.
- `pageSchedule` (`:1372`) resolves the on-call person of a schedule by its UID only, and pages them.
- The incident event stores names read without the organization: `userTarget` (`:308`), `integrationTarget` (`:297`), and the on-call person's UID and name in `scheduleTarget` (`:323`). The author of the policy reads there the name of a stranger, and who is on call in another organization.

## Proposal
1. On create and update, check every target against the organization of the policy, in one function that replaces `rejectServiceAccountTargets`:
   - user: a current member of the organization (`GetMemberByUserAndOrg`), and not a service account;
   - schedule: `GetOnCallSchedule` with the organization;
   - channel: the channel's `OrganizationUID` is the policy's.

   A missing target and a foreign one give the same `VALIDATION_ERROR`, naming the step and the target, so the answer does not say whether the UID exists somewhere else.
2. An update that does not touch the steps stays accepted even when an old target is no longer valid. An update that sends the steps must send valid ones.
3. When the policy runs, apply the same rule: a target outside the organization is skipped and recorded with `NewSkippedIncidentNotification` and its own reason, as `pageSchedule` does today for a schedule it cannot resolve. The next targets and steps continue. This covers the policies already stored, and a member who left since.
4. Read the names of the incident event after that check, so a skipped target shows no name. The person resolved from a schedule must be a member too.
5. No migration: existing rows are not deleted, they stop having an effect outside the organization.

## Tests
- `server/internal/handlers/escalationpolicies/` (service tests), the regressions, which fail before the fix: create and update refused with a user, a schedule and a channel of another organization, and with an unknown UID, all with the same error.
- `server/internal/jobs/jobtypes/job_escalation_step_targets_test.go`: a policy stored directly in the database with a foreign user, schedule and channel. Nothing is sent, a skipped row exists for each, the event contains no foreign name, and a valid target in the same step is still paged.
- A member who left the organization after the policy was saved is skipped.
- Positive control: a member without any notification route still gets the fallback email.
- Positive control: a schedule and a channel of the organization are still paged, and the event names them.
- A service account is still refused with its current error.

## To verify
- A foreign channel receives nothing today: the notification job loads the incident with the channel's organization (`job_notification.go:170`) and fails. Confirm it, keep it, and add the skip before the job is queued so no failing job is created.
- A super admin who is not a member of the organization but is a target today: with this rule they are skipped. Check that no default policy is created that way.
- The other places that accept these UIDs (Terraform provider, config import): they go through the same service functions, or need the same check.
