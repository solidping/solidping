/**
 * @vitest-environment jsdom
 *
 * Spec 2027-01-02-02: the alerts of an incident another tool opened.
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";

import type { IncidentDetail } from "@/api/hooks";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AlertListCard } from "./alert-list-card";

function incident(details?: IncidentDetail["details"], source = true): IncidentDetail {
  return {
    uid: "inc-1",
    state: "active",
    details,
    alertSource: source ? { uid: "src-1", name: "acme Grafana" } : undefined,
  } as IncidentDetail;
}

describe("AlertListCard", () => {
  afterEach(() => cleanup());

  it("lists each alert with its state, labels and link, and opens the tool", () => {
    render(
      <TooltipProvider>
        <AlertListCard
        incident={incident({
          externalUrl: "http://alertmanager:9093",
          alertCount: 2,
          alerts: [
            {
              status: "firing",
              summary: "Disk full",
              startsAt: new Date().toISOString(),
              labels: { instance: "db-1" },
              generatorUrl: "https://prometheus.acme.com/graph",
            },
            { status: "resolved", labels: { alertname: "HighLoad" }, generatorUrl: "javascript:x" },
          ],
        })}
        />
      </TooltipProvider>,
    );
    const rows = screen.getAllByTestId("incident-alert");
    expect(rows.map((row) => row.dataset.status)).toEqual(["firing", "ended"]);
    expect(rows[0].textContent).toContain("Disk full");
    expect(rows[0].textContent).toContain("instance=db-1");
    expect(rows[1].textContent).toContain("HighLoad");
    // A javascript: address never becomes a link.
    expect(screen.getAllByTestId("incident-alert-link")).toHaveLength(1);
    expect(screen.getByTestId("incident-alert-open-tool").getAttribute("href")).toBe(
      "http://alertmanager:9093",
    );
  });

  it("keeps the link to the tool when there is no alert to list", () => {
    render(<AlertListCard incident={incident({ externalUrl: "https://o2.acme.com/a" })} />);
    expect(screen.getByTestId("incident-alert-open-tool")).toBeTruthy();
    expect(screen.queryAllByTestId("incident-alert")).toHaveLength(0);
  });

  it("shows nothing without an alert source, or with nothing to show", () => {
    const { container } = render(
      <>
        <AlertListCard incident={incident({ externalUrl: "https://o2.acme.com/a" }, false)} />
        <AlertListCard incident={incident()} />
      </>,
    );
    expect(container.textContent).toBe("");
  });
});
