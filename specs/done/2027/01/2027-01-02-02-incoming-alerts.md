---
model: opus
effort: high
pr: own
automerge: false
---

# Incoming alerts: an alert of another tool opens an incident, then closes it

## Problem

A team that already has Alertmanager, Grafana, Datadog or OpenObserve cannot hand its paging over to SolidPing. The
escalation policies, the on-call schedules and the channels only work for SolidPing's own checks and for incidents that a
person declares.

The closest thing today is a heartbeat check with a result script that reads the alert. Tried with a real Alertmanager
0.35.1 on `main` at `ac927de`, it loses alerts:

- **Two alerts at the same time are one incident.** The second one pages nobody, because the check is already down. When the
  first one ends, the check goes back to "up" while the second is still firing.
- **A large alert is refused.** A group of 20 instances is 10,876 bytes, over the 8 KiB of a heartbeat (`maxHeartbeatBodyBytes`,
  `server/internal/handlers/heartbeat/handler.go:35`). The answer is a 400, which Alertmanager does not retry.

No user asked for this so far, in the issues or in the feedback. The first version is kept small for that reason: one
integration type, one address, two columns, no table.

## Decisions (2027-01-02)

Chosen on a proposal with mockups:

- **The source is an integration, not a check.** It measures nothing, so it stays out of the check list, of the availability and
  of the status pages.
- **One payload format: the webhook of Alertmanager.** Grafana already sends the same fields. Datadog and OpenObserve let
  the user write the message, so they get a template to paste. No parser per tool.
- **One incident per alert group, not per alert.** 20 machines down make one incident, not 20 calls. PagerDuty and Opsgenie do
  the same behind Alertmanager. The limit: a machine that joins an open group does not page again. The tool chooses
  its groups, hence the `group_by` line in the configuration to copy.
- **The tool closes what it opened.** When the end never comes, the incident stays open until a person resolves it. One
  incident too many is better than an outage closed by mistake.
- **No new value in `incidents.source`.** An incident of a source is a declared incident with an `integration_uid`. A third value
  would rebuild the `incidents` table on SQLite, because of the `check` constraint of migration 045.

## Proposal

### 1. Columns

Append a `SECTION:` to `073_v0_82_0` in both engines while v0.82.0 is not tagged, else take the next free number
(`wiki/conventions/migrations.md`). No existing row is rewritten.

```sql
-- PostgreSQL
alter table incidents add column if not exists integration_uid uuid
  references integrations(uid) on delete set null;
alter table incidents add column if not exists alert_key text;
create unique index if not exists uq_active_alert_incident
  on incidents (integration_uid, alert_key)
  where state = 1 and integration_uid is not null and deleted_at is null;

-- SQLite: the same, both columns are text, without "if not exists" on "add column"
```

| Column | Value | Meaning |
|---|---|---|
| `integration_uid` | `NULL` | Opened by a check or by a person. Every existing incident |
| | an integration | The source that opened it |
| `alert_key` | `{}:{alertname="DiskFull", service="db"}` | The identifier the tool gives to the alert, which links its end to its start |

- The unique index is what guarantees one open incident per alert, also when two messages arrive together (an Alertmanager
  cluster sends duplicates by design).
- **A key over 200 bytes is stored as `sha256:<hex>`.** PostgreSQL refuses an index row over 8 KB, and a group key holds every label
  of `group_by`: without the hash, an alert with long labels would be lost.
- The alerts themselves go to `incidents.details`, see part 4. Deleting an integration is a soft delete, so the name of the
  source stays readable on old incidents.

### 2. The source: a new integration type

`ConnectionTypeAlerts` = `alerts`, "Incoming alerts" in the dashboard (French: "Alertes entrantes"), in the group "Data
sources" of `/integrations/new`.

- **Capabilities**: a new `CanReceiveAlerts`, and neither `CanNotify` nor `CanSource`. `CanSource` means "checks read from it":
  the Freebox line form lists every `canSource` integration (`infra.tsx:363`), and would offer a Prometheus. The "Data
  sources" group shows both capabilities.
- **Settings**: `escalationPolicyUid` (optional, must belong to the organization; empty is the organization's policy), and
  `token`. The server creates the token, `spa_` and 32 random bytes in hex like an enrollment token, and ignores one sent by a client.
- **The token belongs to the source**, not to a person: it keeps working when somebody leaves the team. It is a secret field
  (`conn_secrets.go`), encrypted at rest. An admin reads it on the page of the source, like the signing secret of
  a webhook (`decorateSecrets`, `MaskCredentials`); the other members see that it exists. It is never exported or
  logged, query string included.
- **The slug** is part of the address. The server makes it from the name when none is given, with a number when it is taken.
  Renaming the source does not change it.
- No "send a test" (`TestIntegration` already answers 400 for a type that cannot notify) and no default flag.
- **Replacing a token**: create a second source, point the tool to it, delete the first. The docs say it. No rotation in this
  version.

### 3. The address

`POST /api/v1/alerts/{org}/{source}`, where `source` is the slug or the UID. On `publicOrgAPI`, next to the heartbeat route, so a
renamed organization keeps working.

The token comes in `Authorization: Bearer`, else in `?token=` for the tools that cannot set a header. Compare in constant
time, **and check it before reading the body**.

| Answer | When |
|---|---|
| 200 `{"result": "opened", "incidentUid": "…"}` | Also `updated`, `resolved`, and `ignored` (without `incidentUid`) |
| 400 | The body is not a JSON object |
| 401 | Wrong or missing token, and unknown source: the same answer, so that nobody can list the sources |
| 403 | The source is disabled |
| 413 | Over 1 MiB |
| 429 | 100 incidents of this source are open, and this alert would open one more. Ends and updates always pass |
| 5xx | Something failed here. Alertmanager sends again, and the unique index makes the second try harmless |

- Add `/api/v1/alerts/` to `excludedPrefixes` (`server/internal/middleware/ratelimit.go:39`), like the heartbeats: Alertmanager
  does not retry a 429, so the general limit would lose alerts during an outage, when they matter most.
- Do not require `Content-Type: application/json`. `curl -d` sends another one.

Fields read, all optional. Anything else is ignored, and so is a field with an unexpected type: an odd field never refuses
an alert.

| Field | Used for |
|---|---|
| `status` | `resolved`, `ok` and `recovered`, in any case, close. **Any other value, or none, counts as firing** |
| `groupKey` | `alert_key`. Empty or missing: the title is the key |
| `title`, else `commonAnnotations.summary`, else `commonLabels.alertname`, else "Alert from <source>" | Title, cut at 150 characters |
| `message`, else `commonAnnotations.description` | Description, cut at 3,000 characters |
| `externalURL` | Link "Open in <tool>", `http` and `https` only |
| `alerts[]` | The list of alerts: `status`, `labels`, `annotations.summary`, `startsAt`, `generatorURL` |

### 4. Opening, updating, closing

New file `server/internal/handlers/incidents/alert_source.go`, on the model of `slo_burn.go`, which already opens and closes
incidents that have no check.

| Case | Rule |
|---|---|
| New alert | Opens an incident, notifies the default channels, starts the escalation |
| Alert already open | Refreshes the list of alerts. Pages nobody again, and keeps the acknowledgment and the snooze |
| One machine of the group recovers | The tool still says `firing`: the list is refreshed, the incident stays open |
| End | Resolves the incident (`auto`) and announces it. Ignored when nothing is open |
| Resolved by hand, still firing | The next reminder of the tool opens a new incident. Alertmanager reminds every 4 hours by default |
| The end never comes | Stays open until a person resolves it |
| The alert comes back after its end | A new incident. No reopening: the tool already groups and delays (`group_interval`) |
| Two starts at the same time | One incident: on `db.IsUniqueViolation`, read the winner and update it, as `OpenSLOBurnIncident` does |
| Two ends at the same time | One announcement: resolve only if the row is still open |
| Source deleted or disabled | Its open incidents are resolved, since their end can no longer arrive. New resolution type `source_removed`, with its own sentence wherever `check_deleted` has one (`notifications/check_deleted.go`, `job_incident_resolution_notice.go`, `mqtt.go`) |
| Maintenance window | Ignored, as for a declared incident: the windows cover checks. Dropping an alert during a window would lose it until the next reminder, up to 4 hours after the end. The tools have their own silences |

- The incident is `source = declared`, without target and without `declared_by`. Cancel the pending notifications **before**
  `emitEvent(IncidentResolved)`, or the sweep also drops the announcement.
- The event of the end names the source: "Resolved: Prometheus prod announced the end of the alert".
- **Title and description are written at the opening only.** A person may have edited them since.
- `details.alerts` keeps 50 alerts at most and 1,000 characters per value, and `details.alertCount` the real number. 1 MiB of
  labels does not belong in the incident row.
- **Policy**: in `LoadIncidentCheck` (`jobtypes/incident_check.go`), the stand-in check gets the `escalationPolicyUid` of the source. The rest
  does not change: `escalationcoverage.ResolvePolicy` already falls back to the organization's policy when it is empty or deleted.
  When a person adds a target to the incident, the policy of the source still wins if it has one.
- **Channels**: nothing to write. A declared incident without target already reaches the default channels (`IncidentChannels`).
- The comments that say that only a person resolves a declared incident become "a person, or the source that opened it".

### 5. API

- `alerts` in the integration types of `openapi.yaml`, and the new route with its answers.
- An incident gets `alertSource: {uid, slug, name}`, `null` for all the others. The webhook channel, the MCP tools and the CLI get it with the
  response. `source` stays `declared`.
- The list of incidents accepts `integrationUid`.

### 6. Dashboard

- **Form**: a name and an escalation policy. Two teams with two policies create two sources.
- **Page of the source**: the address and the token with a copy button, then one tab per tool with the configuration to copy,
  already filled in, see part 7. "No alert received yet", or the last incident with a link to all of them.
- **Warning** only when nobody would be told: the organization has no default channel, and neither the source nor the organization has
  an escalation policy.
- **Incidents**: a blue "Alert" chip, the name of the source where the check usually is, the list of alerts, and the link to the tool.
  "Declared by a person" must not show. Acknowledging, snoozing, commenting and resolving do not change.
- Every language of the dashboard, and the new primitives (if any) in the design reference.

### 7. Configuration to copy

Alertmanager:

```yaml
route:
  receiver: solidping
  group_by: [alertname, service]
receivers:
  - name: solidping
    webhook_configs:
      - url: https://solidping.io/api/v1/alerts/acme/prometheus-prod
        http_config:
          authorization:
            credentials: spa_…
```

Without `group_by`, a route is a single group: every alert of the route would share one incident.

Grafana: a contact point of type Webhook with the address, and the token in "Authorization Header, Credentials". Its "Test"
button opens a real incident that nobody closes.

Datadog, payload of the webhook, with `{"Authorization": "Bearer spa_…"}` in the custom headers:

```json
{
  "status": "$ALERT_TRANSITION",
  "groupKey": "$ALERT_CYCLE_KEY",
  "title": "$EVENT_TITLE",
  "message": "$TEXT_ONLY_MSG",
  "externalURL": "$LINK"
}
```

OpenObserve, template of type Web Hook, with a POST destination and the header `Authorization: Bearer spa_…`:

```json
{
  "status": "{alert_status}",
  "groupKey": "{episode_id}",
  "title": "{alert_name}",
  "message": "{rows}",
  "externalURL": "{alert_url}"
}
```

OpenObserve only announces the end when **"Notify on recovery"** is on in the alert. The option is off by default, exists since
1.1.0 and is refused on real-time alerts. Without it, `{episode_id}` is empty: the title is the key, so reminders do not pile
up, but a person has to resolve the incident. The tab says so next to the template.

Anything else:

```bash
curl https://solidping.io/api/v1/alerts/acme/prometheus-prod \
  -H "Authorization: Bearer spa_…" \
  -d '{"status": "firing", "groupKey": "backup-db", "title": "Backup is late"}'
```

### 8. Docs

`web/docs/docs/features/incoming-alerts.md`, with "Since vX" in plain text: the five configurations, the rules of part 4, how to
replace a token, and the link from `incidents.md`, which today says that an incident comes from a check or a person.

## Left out

- Routing rules, filters and field mapping. The tools already have them.
- Sending the acknowledgment back to the tool.
- Closing an incident after a delay.
- A link between an alert and a check or a status page component.
- A severity taken from the labels. The label shows in the list of alerts.
- Terraform, Ansible and the SDKs: after the release, from the new `openapi.yaml`.

## Acceptance criteria

Automated, on SQLite and PostgreSQL where the database is involved:

- [ ] Every row of the table of part 4, and every answer of part 3.
- [ ] 20 identical starts sent together: one incident, one notification, one escalation. The same with 20 ends.
- [ ] A group key of 10 KB opens, updates and closes one incident.
- [ ] The source's policy is used, the organization's when it is empty or deleted, for the first step and for the reminders.
- [ ] A payload of each tool, recorded from the real runs below, as a fixture. A fuzz target on the parser, next to those of #2027.
- [ ] The token is absent from the logs, from the export and from the response to a member who is not an admin.
- [ ] A wrong token with a 1 MiB body is refused without reading the body.
- [ ] Playwright: create a source, copy its address, send an alert with the API, see the incident, send the end, see it
      resolved. Also at 360 px.

By hand, against real tools, with the configuration copied from the page of the source. Write in the PR what was seen:

- [ ] **Alertmanager**: two alerts that overlap give two incidents, each closed by its own end. A group of 20 instances opens one.
- [ ] **Grafana**: an alert rule opens and closes an incident.
- [ ] **OpenObserve 1.1.0 or later**: a scheduled alert opens an incident, and closes it with "Notify on recovery" on. Then with the
      option off: one incident, no duplicate at the next reminder. The template above comes from reading the code of 1.3.0,
      it was never run.
- [ ] **Datadog**: needs an account. Without one, test the template with the values of their documentation, and say so in the docs PR.
