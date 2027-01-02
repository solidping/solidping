import { describe, expect, it } from "vitest";

import {
  alertSourceAddress,
  alertSourceToken,
  alertToolConfig,
  httpLink,
  incidentAlerts,
  isAlertEnded,
} from "./alert-source";

const ADDRESS = "https://status.acme.com/api/v1/alerts/acme/grafana";

describe("the address and the token of an alert source", () => {
  it("uses the slug, and the identifier when there is none", () => {
    expect(alertSourceAddress("https://status.acme.com", "acme", { uid: "u1", slug: "grafana" })).toBe(
      ADDRESS,
    );
    expect(alertSourceAddress("https://status.acme.com", "acme", { uid: "u1" })).toBe(
      "https://status.acme.com/api/v1/alerts/acme/u1",
    );
  });

  it("gives the token to an administrator only", () => {
    expect(alertSourceToken({ settings: { token: "spa_x" } })).toBe("spa_x");
    expect(alertSourceToken({ settings: { token: "****" }, masked: true })).toBeUndefined();
    expect(alertSourceToken({ settings: {} })).toBeUndefined();
  });
});

describe("the configurations to copy", () => {
  const config = alertToolConfig(ADDRESS, "spa_x");

  it("fills in the address and the token", () => {
    expect(config.alertmanager).toContain(`- url: ${ADDRESS}\n`);
    expect(config.alertmanager).toContain("group_by: [alertname, service]");
    expect(config.alertmanager).toMatch(/credentials: spa_x$/);
    expect(config.openobserveHeader).toBe("Authorization: Bearer spa_x");
    expect(config.curl).toContain(ADDRESS);
    expect(config.curl).toContain('"Authorization: Bearer spa_x"');
  });

  it("writes valid JSON where the tool wants JSON", () => {
    expect(JSON.parse(config.datadogHeaders)).toEqual({ Authorization: "Bearer spa_x" });
    expect(JSON.parse(config.datadogPayload)).toMatchObject({
      status: "$ALERT_TRANSITION",
      groupKey: "$ALERT_CYCLE_KEY",
    });
    expect(JSON.parse(config.openobserveTemplate)).toMatchObject({
      status: "{alert_status}",
      groupKey: "{episode_id}",
    });
  });

  it("shows a placeholder to a reader who cannot see the token", () => {
    expect(alertToolConfig(ADDRESS).openobserveHeader).toBe("Authorization: Bearer spa_…");
  });
});

describe("the alerts of an incident", () => {
  it("reads the list, the real count and the link", () => {
    const details = {
      alerts: [{ status: "firing", summary: "Disk full" }],
      alertCount: 30,
      externalUrl: "http://alertmanager:9093",
    };
    expect(incidentAlerts({ details })).toEqual({
      alerts: details.alerts,
      total: 30,
      externalUrl: "http://alertmanager:9093",
    });
  });

  it("is empty without details", () => {
    expect(incidentAlerts({})).toEqual({ alerts: [], total: 0, externalUrl: undefined });
  });

  it("links to http(s) addresses only", () => {
    expect(httpLink("https://grafana.acme.com/a")).toBe("https://grafana.acme.com/a");
    expect(httpLink("javascript:alert(1)")).toBeUndefined();
    expect(httpLink(undefined)).toBeUndefined();
  });

  it.each(["resolved", "OK", " Recovered "])("reads %s as ended", (status) => {
    expect(isAlertEnded(status)).toBe(true);
  });

  it.each(["firing", "", undefined])("reads %s as firing", (status) => {
    expect(isAlertEnded(status)).toBe(false);
  });
});
