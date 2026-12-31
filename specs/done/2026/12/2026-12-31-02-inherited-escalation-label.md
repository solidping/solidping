---
model: sonnet
effort: medium
pr: own
automerge: false
---

# The check form tells a member nobody will be paged, although the organization has a default escalation policy

GitHub Issue: https://github.com/fclairamb/solidping-business/issues/270

## Source

Seen on v0.80.0, on `/d/orgs/:org/checks/:id/edit`, by a member who is not an admin. The Escalation policy field reads "Inherit — currently: nothing" while the organization has a default policy, and incidents do escalate through it. An admin sees the policy's name on the same form. The report's diagnosis is right, including the parent group gap it found by reading the code.

## Problem

`EscalationSelect` (`web/dash0/src/components/checks/form/sections/escalation.tsx`) resolves the label itself, and gets it wrong in several ways:

- **Org default, for a member.** It reads the default with `useOrgSettings(org)` (`:93`), whose endpoint is admin-only: a member gets a 403 on each opening of the form. The default is then undefined, and `inheritedName` falls back to `escalation.nothing` (`:116-118`), which states there is no policy.
- **Loading.** The same fallback shows "nothing" to everybody until the policies, the groups and the settings are loaded.
- **Parent groups.** Only the check's direct group is read (`:107-110`). The server walks up the parents: `escalationcoverage.ResolvePolicy` (`server/internal/escalationcoverage/resolve.go:41`) takes the check's policy, then the nearest group's (at most `MaxCheckGroupDepth` = 3 levels), then the organization default. The label is wrong for admins too when the policy is set on a parent group.
- **Sub-groups.** `variant="group"` goes straight to the organization default. That dates from before nested groups (spec 2026-12-08-02): the checks of a sub-group without a policy take its parent's.
- **Deleted policies.** The server ignores a reference to a soft-deleted policy and goes on up the chain. The label stops at that reference and shows "nothing".
- **Group created in the form.** `check-form.tsx:3488` passes `checkGroups`, not the list merged with `inlineGroups` (`:2170`), so a group just created there is unknown to the label until the list is refetched.

Nothing a member can read names the default policy today: `defaultEscalationPolicyUid` is only in the organization settings, and `usedBy.orgDefault` only in the monitoring coverage report. Both are admin-only, and must stay so.

## Why a spec

- "A new or changed API endpoint, permission or resource, job type, or OpenAPI change?": the policies list needs a new response field.
- "Fix plus test over ~4 source files or ~150 changed lines?": server, OpenAPI, dashboard hooks, the picker, its two callers, and tests at three levels.

## Proposal

1. **API.** `GET /api/v1/orgs/:org/escalation-policies` returns `isDefault` (boolean) on every item: true for the organization's default policy. Every role that lists the policies gets it.
   - `server/internal/handlers/escalationpolicies/service.go`: `ListPoliciesWithCounts` reads the organization once and sets `IsDefault` on `PolicyListItem`. A failed read is an error, never `false` everywhere.
   - `server/internal/handlers/escalationpolicies/handler.go`: `IsDefault *bool` with `json:"isDefault,omitempty"` on `policyJSON`, set by the list only, like `usageCheckCount`.
   - `server/internal/app/openapi/openapi.yaml`, schema `EscalationPolicy`: document it as present on the list response only, not required. Do not regenerate `server/pkg/client` (`wiki/conventions/generated-client.md`).
   - No migration, and no change to the access rules of the settings endpoint.
2. **Resolution.** A pure function in a new `web/dash0/src/lib/inherited-escalation.ts` mirrors `ResolvePolicy` without the check's own policy. It takes the policies, the groups and the starting group uid, and returns one of three results: a policy, none, or unknown.
   - Walk from the starting group with its ancestors (`groupAncestors`, `web/dash0/src/lib/check-group-tree.ts`), at most `MAX_CHECK_GROUP_DEPTH` levels. Take the first policy that is in the policies list, and skip a uid that is not.
   - Then the policy with `isDefault`, then none.
   - Unknown while the policies are not loaded, or while a starting group is given and the groups are not loaded. A failed request stays unknown.
   - A starting group missing from the loaded groups falls through to the default, as on the server.
3. **Picker** (`escalation.tsx`):
   - Remove `useOrgSettings` and use the function above for the trigger and the option.
   - "Inherit — currently: <name>" for a policy, with the silent suffix as now, "Inherit — currently: nothing" only for none, and a new `escalation.inherit` key ("Inherit") for unknown.
   - For `variant="group"`, the caller passes the selected parent, and the walk starts there. Without a parent, it goes to the default.
   - Update the comments and the prop docs that describe the old chain.
   - Add `escalation.inherit` to the fourteen `src/locales/<lang>/checks.json`, with the verb each one already uses in `inheritCurrently`.
4. **Callers.**
   - `web/dash0/src/components/shared/check-form.tsx:3483`: pass the list merged with the inline groups, but still `undefined` while `checkGroups` is not loaded (`availableGroups`, `:2169`, turns that into an empty list, which would read as loaded). The label follows the group selected in the form before it is saved.
   - `web/dash0/src/routes/orgs/$org/check-groups.$uid.edit.tsx:389`: pass the groups and the form's `parentUid`, so the label follows a change of parent before it is saved.
5. **Cache** (`web/dash0/src/api/hooks.ts`): add `isDefault?: boolean` to `EscalationPolicy`, and make `useUpdateOrgSettings` also invalidate `["escalationPolicies", org]`. Otherwise an admin who changes the default keeps seeing the old one.

Out of scope: a default badge on the policies page, and the other uses of `useOrgSettings`.

## Tests

- `server/internal/handlers/escalationpolicies/counts_test.go`: with a default set, only that policy has `IsDefault`. Without one, none has.
- A route test in `server/internal/app/` (see `newMembersRouteEnv`): as `user` and as `viewer`, the policies list answers 200 with `isDefault: true` on the default and `false` on another policy, and `GET /orgs/:org/settings` still answers 403.
- `web/dash0/src/lib/inherited-escalation.test.ts`: policy on the direct group, on the parent, on the grandparent. The nearest wins over a farther one and over the default. A deleted policy on a group falls through. No policy at all gives none. Policies or groups not loaded give unknown.
- `web/dash0/src/components/checks/form/sections/escalation.test.tsx`:
  - replace the case that expects "nothing" for a non-admin: it pins the bug;
  - with data loaded, the trigger shows the default's name, the parent group's policy, or "nothing" when there is no policy;
  - while loading and after a failed request, it reads exactly "Inherit";
  - the picker never calls `useOrgSettings`;
  - `variant="group"` shows the parent's policy, and the default without a parent.
- `web/dash0/e2e/escalation-assignment.spec.ts`: a `user` member of an organization with a default policy opens the check edit form, sees the policy's name, and the page sends no request to `/settings`. Same form with a policy on a parent group. Seed the member like `e2e/org-members-admin-gate.spec.ts`, in an organization of its own.

The PR shows the escalation field before and after, as a non-admin member: once with an organization default, once with a policy on a parent group.

## Closing the issue

This spec closes fclairamb/solidping-business#270. The implementing PR body must carry the line `Closes fclairamb/solidping-business#270`. When the spec is archived to `specs/done/`, check that the issue is closed, and close it by hand if it is not:

    gh issue close 270 --repo fclairamb/solidping-business --comment "Implemented by <PR or commit>; spec: <archived spec path>"
