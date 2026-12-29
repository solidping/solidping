---
model: opus
effort: medium
pr: own
---

# A `user` can replace the organization's Slack integration by reinstalling over it

## Problem

Found by the security scan of 2026-12-29 (finding N3).

**Severity: Medium.** Triggered by any member with the `user` role.

Since GHSA-jccr-gw48-wq9m, only an admin may create, edit or delete an integration. The OAuth install is an exception: spec 2026-12-01-11 lets a `user` connect a workspace. But the same route accepts the UID of an existing integration, and then overwrites it:

- `POST .../integrations/slack/install-url` is on `orgGroup` (`server/internal/app/server.go:2983`), so a `user` passes.
- The callback only asks for the `user` role (`server/internal/integrations/slack/install_member.go:140`), then calls `updateExistingChannel` (`install_member.go:55`).
- `updateExistingChannel` (`server/internal/integrations/slack/service.go:736`) replaces the workspace, the bot token and the scopes, and drops the default channel. It does not compare the new workspace with the old one.

Impact: a `user` can move the organization's Slack integration to a workspace they own. The checks and escalation policies that use it keep the same integration UID, so incident notifications leave the organization's Slack and go to that workspace once a default channel is set there, which happens when the bot is invited to a channel (`slack/events.go:513`). The real team gets no alert.

Two routes have the same gate, with a smaller effect:

- Discord `install-url` (`server.go:3000`): it also takes a target integration, and its callback (`server/internal/integrations/discord/service.go`, `createOrUpdateConnection`) checks no role at all.
- Teams `link-code` (`server.go:2974`).

## Proposal

1. Slack and Discord: when the request names an existing integration, require an admin (or owner, or super admin) to get the install URL. Without a target, keep the current rule.
2. Check the role again in both callbacks, from the database, for the user who started the install: the role can change in between, and the check on the route alone is not enough. Discord's callback needs the member check Slack already has (`authorizeMemberInstall`).
3. Same check when no target is given but the install finds an existing integration of the organization for the same workspace or guild: a `user` may refresh the token of the same workspace, and nothing else.
4. Reinstalling over an integration with a different workspace or guild: record it in the audit log with the old and the new workspace IDs.
5. Teams `link-code`: require an admin if the code can repoint an existing integration. Otherwise leave it and say so in the PR.
6. dash0: hide "Reconnect" on an existing integration for a `user`, and show the refusal properly when the API answers 403.
7. Update the roles table of `web/docs/docs/configuration/authentication.md`.

## Tests

- A `user` asking for an install URL with an existing integration gets 403, for Slack and Discord. Fails before the fix.
- An admin gets the URL and is demoted to `user` before the callback: the callback refuses, and the stored workspace and token are unchanged. Fails before the fix.
- Positive controls: an admin reconnects the integration to the same workspace and to another one; a `user` still connects a new Slack workspace, as spec 2026-12-01-11 decided.
- The audit entry exists after a move to another workspace.

## To verify

- What a Teams link code can change on an integration that is already linked.
