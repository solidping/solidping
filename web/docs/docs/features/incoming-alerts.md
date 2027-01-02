---
sidebar_position: 2
title: Incoming alerts
---

# Incoming Alerts

*Since v0.82.*

Alertmanager, Grafana, Datadog, OpenObserve or a script can hand their alerts over to SolidPing. The alert opens an incident, which pages like any other: default channels, escalation policy, reminders, acknowledgment. The end of the alert closes the incident.

## Create a source {#create-a-source}

1. Open **Integrations**, **Add integration**, and pick **Incoming alerts**.
2. Give it a name, and optionally an escalation policy. Without one, the organization's default policy is used. Two teams with two policies need two sources.
3. The page of the source shows its **address**, its **token**, and one tab per tool with the configuration already filled in.

Only an administrator can read the token. The address holds the slug of the source, which does not change when you rename it.

The page warns you when nobody would be told: the organization has no default channel, and neither the source nor the organization has an escalation policy.

## Alertmanager {#alertmanager}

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

Keep `group_by`: without it a route is a single group, and every alert of the route shares one incident.

## Grafana {#grafana}

Create a contact point of type **Webhook**. Paste the address in **URL**, and the token in **Authorization Header, Credentials**. Then send a notification policy to this contact point.

The **Test** button of Grafana opens a real incident that nobody closes. Resolve it yourself.

## Datadog {#datadog}

In the Webhooks integration, create a webhook with the address, this payload:

```json
{
  "status": "$ALERT_TRANSITION",
  "groupKey": "$ALERT_CYCLE_KEY",
  "title": "$EVENT_TITLE",
  "message": "$TEXT_ONLY_MSG",
  "externalURL": "$LINK"
}
```

and these custom headers:

```json
{"Authorization": "Bearer spa_…"}
```

Then add `@webhook-<name>` to the message of your monitors.

## OpenObserve {#openobserve}

Create a template of type **Web Hook**:

```json
{
  "status": "{alert_status}",
  "groupKey": "{episode_id}",
  "title": "{alert_name}",
  "message": "{rows}",
  "externalURL": "{alert_url}"
}
```

Then create a destination that uses it, with the method POST, the address, and the header `Authorization: Bearer spa_…`.

- Turn on **Notify on recovery** in the alert. It is off by default, exists since OpenObserve 1.1.0, and is refused on real-time alerts. Without it OpenObserve never announces the end: its reminders update the same incident, and a person has to resolve it.
- `{rows}` is empty until the alert has a row template.
- OpenObserve refuses a destination on a private address. If your SolidPing is on one, add it to `ZO_SSRF_ALLOWED_HOSTS` (a name) or `ZO_SSRF_ALLOWED_CIDRS` (an IP address) on the OpenObserve server.

## Anything else {#anything-else}

Any tool that can send a JSON request works:

```bash
curl https://solidping.io/api/v1/alerts/acme/prometheus-prod \
  -H "Authorization: Bearer spa_…" \
  -d '{"status": "firing", "groupKey": "backup-db", "title": "Backup is late"}'
```

Send `"status": "resolved"` with the same `groupKey` to close the incident.

A tool that cannot set a header can put the token in the address: `?token=spa_…`. Prefer the header, since addresses often end up in logs.

## What is read {#fields}

The format is the webhook of Alertmanager. Every field is optional, and the others are ignored.

| Field | Used for |
|-------|----------|
| `status` | `resolved`, `ok` and `recovered`, in any case, close the incident. Any other value, or none, counts as firing |
| `groupKey` | Links the end of an alert to its start. Without it, the title does |
| `title`, else `commonAnnotations.summary`, else `commonLabels.alertname` | Title, cut at 150 characters |
| `message`, else `commonAnnotations.description` | Description, cut at 3,000 characters |
| `externalURL` | The "Open in" link, `http` and `https` only |
| `alerts[]` | The list of alerts on the incident, 50 at most: `status`, `labels`, `annotations.summary`, `startsAt`, `generatorURL` |

## When an incident opens and closes {#rules}

| Case | What happens |
|------|--------------|
| New alert | An incident opens, notifies the default channels and starts the escalation |
| The alert is already open | The list of alerts is refreshed. Nobody is paged again, and the acknowledgment and the snooze are kept |
| One machine of the group recovers | The list is refreshed, and the incident stays open |
| The alert ends | The incident is resolved, and its end is announced |
| You resolve it and the alert still fires | The next reminder of the tool opens a new incident. Alertmanager reminds every 4 hours by default |
| The end never comes | The incident stays open until a person resolves it |
| The alert comes back after its end | A new incident opens |
| The source is deleted or disabled | Its open incidents are closed, since their end can no longer arrive |
| A maintenance window is open | Nothing changes: windows cover checks. Use the silences of the tool |

The title and the description are written when the incident opens, and never changed by the tool afterwards.

A machine that joins an open group does not page again. The tool chooses the groups, for example with `group_by` in Alertmanager.

## Answers {#answers}

| Answer | When |
|--------|------|
| 200 | `{"result": "opened", "incidentUid": "…"}`, also `updated`, `resolved`, and `ignored` (the end of an alert that is not open) |
| 400 | The body is not a JSON object |
| 401 | Wrong or missing token, or unknown source |
| 403 | The source is disabled |
| 413 | The body is over 1 MiB |
| 429 | 100 incidents of this source are open, and this alert would open one more |
| 5xx | SolidPing failed. Sending the same alert again is harmless |

The address is not subject to the general rate limit.

## Replace a token {#replace-a-token}

1. Create a second source.
2. Point the tool to its address and its token.
3. Delete the first source. Its open incidents are closed, and the next reminder of an alert that still fires opens a new one on the second source.
