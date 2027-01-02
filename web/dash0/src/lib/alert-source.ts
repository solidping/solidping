import type { Integration, IncidentDetail } from "@/api/hooks";

/**
 * Alert sources (spec 2027-01-02-02): the integration another tool posts its
 * alerts to. The address and every configuration to copy are built here, so
 * the page of the source and its tests share one text.
 */

/** What replaces the token for a member who cannot read it. */
const HIDDEN_TOKEN = "spa_…";

export type AlertTool = "alertmanager" | "grafana" | "datadog" | "openobserve" | "other";

export const ALERT_TOOLS: AlertTool[] = [
  "alertmanager",
  "grafana",
  "datadog",
  "openobserve",
  "other",
];

/** The address of a source. The slug is made by the server and does not
 * change when the source is renamed. */
export function alertSourceAddress(
  origin: string,
  org: string,
  source: Pick<Integration, "uid" | "slug">,
): string {
  return `${origin}/api/v1/alerts/${org}/${source.slug || source.uid}`;
}

/** The token of a source, undefined when the reader is not an administrator. */
export function alertSourceToken(
  source: Pick<Integration, "settings" | "masked">,
): string | undefined {
  const token = source.settings?.token;
  return !source.masked && typeof token === "string" && token ? token : undefined;
}

export interface AlertToolConfig {
  alertmanager: string;
  datadogPayload: string;
  datadogHeaders: string;
  openobserveTemplate: string;
  openobserveHeader: string;
  curl: string;
}

const DATADOG_PAYLOAD = `{
  "status": "$ALERT_TRANSITION",
  "groupKey": "$ALERT_CYCLE_KEY",
  "title": "$EVENT_TITLE",
  "message": "$TEXT_ONLY_MSG",
  "externalURL": "$LINK"
}`;

const OPENOBSERVE_TEMPLATE = `{
  "status": "{alert_status}",
  "groupKey": "{episode_id}",
  "title": "{alert_name}",
  "message": "{rows}",
  "externalURL": "{alert_url}"
}`;

/** The configurations to copy, filled in with the address and the token. */
export function alertToolConfig(address: string, token = HIDDEN_TOKEN): AlertToolConfig {
  return {
    alertmanager: `route:
  receiver: solidping
  group_by: [alertname, service]
receivers:
  - name: solidping
    webhook_configs:
      - url: ${address}
        http_config:
          authorization:
            credentials: ${token}`,
    datadogPayload: DATADOG_PAYLOAD,
    datadogHeaders: `{"Authorization": "Bearer ${token}"}`,
    openobserveTemplate: OPENOBSERVE_TEMPLATE,
    openobserveHeader: `Authorization: Bearer ${token}`,
    curl: `curl ${address} \\
  -H "Authorization: Bearer ${token}" \\
  -d '{"status": "firing", "groupKey": "backup-db", "title": "Backup is late"}'`,
  };
}

/** One alert of the group, as the server keeps it on the incident. */
export interface ListedAlert {
  status?: string;
  summary?: string;
  startsAt?: string;
  generatorUrl?: string;
  labels?: Record<string, string>;
}

/** The alerts of an incident, how many the group really has, and the link to
 * the tool. */
export function incidentAlerts(incident: Pick<IncidentDetail, "details">): {
  alerts: ListedAlert[];
  total: number;
  externalUrl?: string;
} {
  const details = incident.details;
  const alerts = Array.isArray(details?.alerts) ? details.alerts : [];
  return {
    alerts,
    total: Math.max(details?.alertCount ?? 0, alerts.length),
    externalUrl: httpLink(details?.externalUrl),
  };
}

/** An http(s) address, and nothing else: it becomes a link. */
export function httpLink(value: string | undefined): string | undefined {
  return value && /^https?:\/\//i.test(value) ? value : undefined;
}

/** Whether one listed alert has ended, with the words the server reads. */
export function isAlertEnded(status: string | undefined): boolean {
  return ["resolved", "ok", "recovered"].includes((status ?? "").trim().toLowerCase());
}
