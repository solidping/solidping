---
model: opus
effort: xhigh
---

# Jira and Linear integrations: an incident opens a ticket

Asked by Florent on 2027-01-02: new integrations, used like any other alert recipient (like Slack).
Backlog: no user has asked for it yet. Move it to `specs/todos/` when one does.

## Problem

SolidPing cannot open a ticket when an incident starts. Teams that follow their work in Jira or Linear copy the
incident by hand, or build a relay behind the generic webhook. Nothing in the server, the dashboard or the docs
mentions either tool.

## Proposal

Two integration types, `jira` and `linear`. They are notification channels (`CanNotify`), so they are attached the
same two ways as Slack:

- **to a check**: the ticket is created when the incident opens;
- **to a step of an escalation policy**: the ticket is created when that step fires, for example "still open after
  15 minutes". The docs recommend this one, because a flapping check then does not fill the backlog.

**One incident has one ticket per integration**, whatever the number of events, retries, escalation steps and
repeats. What happens next to the incident is written on that ticket.

### What each event does

| Event | No ticket yet | Ticket exists |
|---|---|---|
| `incident.created` | create | nothing |
| `incident.escalated` (threshold or policy step, each repeat) | create | nothing |
| `incident.reopened` | create | comment, and undo the move made on resolve |
| `incident.acknowledged`, `incident.unacknowledged` | nothing | comment with who and from where |
| `incident.comment` | nothing | comment with the author and the text |
| `incident.resolved` | nothing | comment with the duration, and move the ticket if configured |
| `incident.reminder` | never sent (`NotifiesReminders: false`) | never sent |

- A rolled-up child (`pagingSuppressed`) gets no ticket: it is not fanned out today, nothing to add.
- A degraded incident gets one, titled as degraded like in the other senders.
- A quiet incident gets none. It is an alert without a listed incident, and a ticket is a record.
- A declared incident gets one when its channels include the integration.
- When the ticket was deleted on the other side, a reopen creates a new one and the other events do nothing.

### Settings

| | Jira | Linear |
|---|---|---|
| Account | `site_url` (`https://<site>.atlassian.net`), `email`, `api_token` (secret) | `api_key` (secret) |
| Destination | `project_key`, `issue_type_id` | `team_id`, `project_id` (optional) |
| Ticket | `labels`, `priority_id` (both optional) | `label_ids`, `priority` (both optional) |
| On resolve | `resolved_status_id` (optional, default: comment only) | `resolved_state_id` (same) |

- By default a recovery only adds a comment: the check being green again does not mean that the work is finished.
- Secrets go in `connectionSecretFields`, the rest stays public so the form can show it.
- `isDefault` starts unticked for these two types, with a line that says a default ticket integration opens one
  ticket per incident of every new check.
- Several projects means several integrations. No override per check in this version.

### Ticket content

- Title: the incident title and its number, `api-prod is down (#42)`.
- Body: cause, check name and type, start time, failing regions, check group and labels, link to the incident and to
  the check. The same fields as the Slack card, nothing more.
- Check names, causes and comments are text from users or from a monitored server. In Jira they go in ADF text nodes,
  where nothing is interpreted. In Linear the body is Markdown: escape them (`markup_escape.go`) and make sure that a
  comment cannot mention a Linear user.

## Design

### 1. Follow-ups must reach an integration used only in an escalation step

This comes first: without it, half of the feature does not work. `queueNotifications` and
`commentFanoutConnections` (`server/internal/handlers/incidents/`) only read `ListChannelsForCheck`. An integration
used in an escalation step and not attached to the check gets `incident.escalated` and nothing after: the ticket
would stay open with no word of the recovery.

- Add `FollowsEscalation` to `SenderCapabilities`, true for `jira` and `linear` only.
- On resolved, reopened, acknowledged, unacknowledged and comment events, add to the check's channels the
  integrations of that kind that have an `incident_notifications` row with the source `escalation_connection` for this
  incident. Each integration once, and never a disabled or deleted one.
- The other channels keep their behaviour. A Slack channel used only in a step has the same gap, but its thread is
  stored once per incident and not per channel, so it needs its own change.

### 2. One ticket, even with concurrent jobs

A check channel and a first step without delay queue two jobs for the same integration at the same moment, and a
request can time out after the ticket was created.

- Ticket reference in `state_entries` (no migration), organization-scoped, key
  `incidents/<incident uid>/tickets/<integration uid>`, no expiry. Value: claim, ticket id, key (`OPS-123`), URL, and
  the status before SolidPing moved it. Add it to `wiki/conventions/state-entries.md`.
- Claim the key with `SetStateEntryIfNotExists` before the call to the provider. A job that finds a claim without a
  ticket returns a retryable error and finds the ticket on its next attempt (1 minute later). This covers a resolve
  that arrives during the creation.
- The retry chain that owns the claim (`Payload.EventKey`) may create again. After 2 minutes without a ticket, any
  other event that creates may take the claim over.
- An acknowledgment or a snooze cancels every pending job of the incident (`CancelPendingForIncident`), including the
  retry of a creation that just failed: the ticket would then never exist. Exempt the notification jobs whose
  `channelType` is `jira` or `linear` from that sweep, except on resolve. Steps not fired yet stay cancelled: someone
  took the incident, so the policy has nothing left to do.
- A resolve that finds a claim without a ticket after those 2 minutes looks the ticket up (next two points), and does
  nothing when there is none.
- **Linear**: `issueCreate` accepts an `id` in UUID v4 format. Generate it, store it in the claim, and reuse it on
  every attempt. An attempt that finds the id already used reads that issue instead of creating another.
- **Jira** has no such key. Put a label `solidping-<first 8 characters of the incident uid>` on the ticket and, on every
  attempt after the first, search for it before creating. Jira's search lags by a few seconds to a few minutes after a
  write, so a duplicate stays possible after a timeout. Accept it and say so in the docs.

### 3. Senders

`server/internal/notifications/{jira,linear}.go`, with the API clients in `server/internal/integrations/{jira,linear}/`
and the shared lifecycle (claim, event table, move and undo) in one file, `notifications/ticket.go`. A third tool must
only need a client.

- **Linear**: GraphQL at `https://api.linear.app/graphql`, key in `Authorization` without `Bearer`. An error can come
  with HTTP 200: read `errors`. HTTP 429 with `Retry-After` is retryable. The incident link is an attachment, which
  Linear keeps unique per URL and issue.
- **Jira Cloud**: REST v3 with basic auth (email and token). A token with scopes, and any token of a service account,
  only works through `https://api.atlassian.com/ex/jira/{cloudId}`; a token without scopes works on the site URL. Find
  out which one answers when the settings are saved, and store it as a server-owned setting.
- Moving a Jira ticket goes through a transition of its workflow: pick, among those available on the ticket, one that
  leads to the chosen status. When there is none, or when it needs a field, the comment says that the ticket was not
  moved. The delivery is not a failure.
- On reopen, move the ticket back only if it is still in the status where SolidPing put it. Someone who moved it since
  has the last word.
- 401 and 403 are a `ConfigError` ("API token"). Jira tokens expire after one year at most, so this will happen on
  every installation: the existing `lastDeliveryError` on the integration page must read "token expired or revoked".
- `site_url` only accepts `https://*.atlassian.net`. Both senders use the guarded HTTP client and `readCappedBody`.

### 4. Setup in the dashboard

Nobody knows the id of a Linear team or a Jira status. `POST /orgs/:org/integrations/ticket-options` (admin only, same
idea as `a2a/resolve-card`) takes a type and its settings, saved or not, and returns the account name, the
destinations, and for the chosen one its issue types or labels, priorities and statuses. The form shows
them as lists once the key is valid.

**Test connection** creates nothing. It checks the account, the destination, the issue type and the status. In Jira it
also lists the required fields that SolidPing does not fill, and names them: "Bug in OPS requires Component. Choose
another issue type or make the field optional."

### 5. On the incident

- `GET /orgs/:org/incidents/:uid` returns `tickets: [{integrationUid, type, key, url}]`, on the detail only, like
  `acknowledgedByActor`.
- The incident page shows `OPS-123` with the tool's icon, as a link, in the header. Its notification row carries the key
  through `Payload.MessageID`.

### 6. Everything a new type touches

`ConnectionType` constants and `AllConnectionTypes`, `validConnectionTypes`, `senderFactories`, `connectionSecretFields`,
`severities.allowedChannels` (without it a step with a severity skips the integration), `openapi.yaml`, the dashboard type
lists, icon and labels in every language, `web/docs/docs/configuration/notifications.md`, and the lists of types in the
docs of the Terraform provider and the Ansible collection.

## Not in this version

- **From the ticket to SolidPing** (closing the ticket resolves the incident). It needs inbound webhooks, and the check
  already decides when an incident ends.
- A "Create a ticket" button on the incident, and linking an existing ticket.
- OAuth. It needs an application registered with each vendor, and one per self-hosted instance. A pasted key works the
  same everywhere.
- Jira Data Center: new customers cannot buy it since March 2026, and it becomes read-only in March 2029.
- GitHub and GitLab issues, ServiceNow. The shared part of section 3 is made for them.
- Custom Jira fields, assignee and due date.

## Open questions

1. **Quiet incidents: no ticket, or a ticket like the others?** Recommended: no ticket.
2. **Resolve: comment only, or move the ticket by default?** Recommended: comment only, the move is a setting.
3. **Both tools at once?** Recommended: Linear first with the shared part, then Jira in a second PR. Linear has the
   idempotent creation and no required fields, so it proves the lifecycle with less. If the first request is for
   Jira, start with Jira.

## To check before starting

The pages of the Jira REST reference could not be read while writing this spec. Confirm there:

- the scopes needed to create, comment, search and move a ticket, and to read projects, statuses and required fields;
- that v3 wants ADF for descriptions and comments, and how a transition names its target status;
- how to get the `cloudId` of a site from its URL;
- the answer of Linear's `issueCreate` when the `id` already exists, and the smallest set of permissions for its API key.

Already confirmed: [Linear API](https://linear.app/developers/graphql),
[rate limits](https://linear.app/developers/rate-limiting), [attachments](https://linear.app/developers/attachments) and
the `IssueCreateInput` of its public schema;
[Atlassian tokens](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/),
[service accounts](https://support.atlassian.com/user-management/docs/manage-api-tokens-for-service-accounts/),
[Jira search delay](https://developer.atlassian.com/cloud/jira/platform/search-and-reconcile/) and
[Data Center dates](https://www.atlassian.com/licensing/data-center-end-of-life).

## Acceptance criteria

- [ ] An integration attached to a check creates one ticket when the incident opens, with the link to the incident.
- [ ] The same integration in an escalation step creates it when the step fires, and not if the incident ends before.
- [ ] Attached to both, with a first step without delay: one ticket. Same after a retry, a repeat and a relapse.
- [ ] A creation that fails once, with an acknowledgment before its retry, still gives a ticket.
- [ ] An integration used only in a step gets the acknowledgment, the comments and the recovery. Control: an integration
      that no step reached gets nothing.
- [ ] Linear: a creation that times out after the server accepted it, then is retried, gives one ticket.
- [ ] With a resolved status, the ticket moves on resolve and comes back on reopen. Moved by someone in between, it stays.
- [ ] An impossible transition leaves a comment and the delivery counts as sent.
- [ ] An expired token shows on the integration page, and is not retried.
- [ ] The test creates no ticket, and names a required Jira field that SolidPing does not fill.
- [ ] A check name and a comment with markup and a mention show as plain text in both tools.
- [ ] The incident page links to the ticket. The key never appears in an API response, a log or a delivery record.
- [ ] Tests run against fake Jira and Linear servers, on SQLite and PostgreSQL for the claim.
