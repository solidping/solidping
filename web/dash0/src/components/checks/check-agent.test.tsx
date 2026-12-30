/**
 * @vitest-environment jsdom
 *
 * Spec 2026-12-28-01: the "Run on" select of the check form, and the state of
 * the agent on the check page.
 */
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@/i18n";
import type { Check, CheckAgent } from "@/api/hooks";
import { CheckAgentNotice } from "./check-agent-notice";
import { AgentSelect } from "./form/agent-select";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, "data-testid": testId }: { children: ReactNode; "data-testid"?: string }) => (
    <a data-testid={testId}>{children}</a>
  ),
}));

afterEach(cleanup);

const umbrel: CheckAgent = { uid: "u-umbrel", name: "umbrel", status: "online" };

function renderSelect(props: Partial<Parameters<typeof AgentSelect>[0]>) {
  render(
    <AgentSelect
      org="acme"
      location="@office"
      agents={[
        { uid: "u-umbrel", name: "umbrel", online: true },
        { uid: "u-nas", name: "nas", online: false },
      ]}
      stored={undefined}
      value=""
      onChange={() => {}}
      cleared={undefined}
      listing={false}
      warnings={[]}
      error={undefined}
      canManageLocations={false}
      relay={undefined}
      {...props}
    />,
  );
}

describe("AgentSelect", () => {
  it("starts on any agent, and suggests a choice", () => {
    renderSelect({ warnings: [{ name: "agentUid", code: "AGENT_CHOICE_SUGGESTED", message: "server text" }] });
    expect(screen.getByTestId("check-agent-select").textContent).toBe("Any agent of this location");
    expect(screen.getByTestId("check-agent-warning-suggested").textContent).toContain("the agent's own machine");
  });

  it("is hidden with other regions, and says the choice was dropped", () => {
    renderSelect({ location: null });
    expect(screen.queryByTestId("check-agent-select")).toBeNull();
    cleanup();

    renderSelect({ location: null, cleared: "umbrel" });
    expect(screen.queryByTestId("check-agent-select")).toBeNull();
    expect(screen.getByTestId("check-agent-cleared").textContent).toContain("umbrel");
  });

  it("keeps showing the saved agent once it is gone", () => {
    renderSelect({ agents: [], stored: { ...umbrel, status: "deleted" }, value: "u-umbrel" });
    expect(screen.getByTestId("check-agent-select").textContent).toBe("umbrel (deleted)");
  });

  it("says where a listing check now lists, and what stays", () => {
    renderSelect({ stored: umbrel, value: "u-nas", listing: true });
    const text = screen.getByTestId("check-agent-listing-moved").textContent;
    expect(text).toContain("list what runs on nas");
    expect(text).toContain("keep running on umbrel");
    cleanup();

    renderSelect({ stored: umbrel, value: "u-nas" });
    expect(screen.queryByTestId("check-agent-listing-moved")).toBeNull();
  });

  it("links to the monitor for admins only, and shows an unknown finding as is", () => {
    const warnings = [
      { name: "agentUid", code: "AGENT_NOT_MONITORED", message: "server text" },
      { name: "agentUid", code: "AGENT_NEW_RULE", message: "a newer server says" },
    ];
    renderSelect({ value: "u-umbrel", warnings });
    expect(screen.getByTestId("check-agent-warning-notMonitored").textContent).toContain("if umbrel goes offline");
    expect(screen.getByTestId("check-agent-warning-other").textContent).toBe("a newer server says");
    expect(screen.queryByTestId("check-agent-restore-monitor-link")).toBeNull();
    cleanup();

    renderSelect({ value: "u-umbrel", warnings, canManageLocations: true });
    expect(screen.getByTestId("check-agent-restore-monitor-link")).toBeTruthy();
  });

  it("offers to go through the location when the agent cannot run the type", () => {
    const warnings = [{ name: "agentUid", code: "AGENT_CANNOT_RUN_TYPE", message: "server text" }];
    renderSelect({ value: "u-umbrel", warnings });
    expect(screen.queryByTestId("check-agent-use-relay")).toBeNull();
    cleanup();

    const onUse = vi.fn();
    renderSelect({ value: "u-umbrel", warnings, relay: { location: "Office", isPending: false, onUse } });
    const offer = screen.getByTestId("check-agent-use-relay");
    expect(offer.textContent).toBe("Use Office as a relay");
    expect(screen.getByTestId("check-agent-warning-cannotRun").textContent).toContain("Office can relay it");
    fireEvent.click(offer);
    expect(onUse).toHaveBeenCalledOnce();
  });

  it("shows why the server refuses the agent", () => {
    renderSelect({ value: "u-umbrel", error: "This agent is revoked." });
    expect(screen.getByTestId("check-agent-select").getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByTestId("check-agent-error").textContent).toBe("This agent is revoked.");
  });
});

describe("CheckAgentNotice", () => {
  const check = (agent?: CheckAgent) => ({ uid: "c", agent, agentUid: agent?.uid }) as Check;

  it("says which agent runs the check", () => {
    render(<CheckAgentNotice org="acme" check={check(umbrel)} isAdmin />);
    expect(screen.getByTestId("check-runs-on").textContent).toContain("Runs on umbrel");
    expect(screen.queryByTestId("check-agent-away")).toBeNull();
  });

  it.each(["offline", "revoked", "deleted"] as const)("explains the missing data when the agent is %s", (status) => {
    render(<CheckAgentNotice org="acme" check={check({ ...umbrel, status })} isAdmin />);
    expect(screen.getByTestId("check-runs-on-status").dataset.status).toBe(status);
    expect(screen.getByTestId("check-agent-away").textContent).toContain(status);
    expect(screen.getByTestId("check-agent-link")).toBeTruthy();
    cleanup();

    render(<CheckAgentNotice org="acme" check={check({ ...umbrel, status })} isAdmin={false} />);
    expect(screen.queryByTestId("check-agent-link")).toBeNull();
  });

  const warned = (code: string, extra: Partial<Check> = {}) =>
    ({
      ...check(umbrel),
      regionWarnings: [{ name: "agentUid", code, message: "server text" }],
      ...extra,
    }) as Check;

  it.each([
    ["AGENT_CANNOT_RUN_TYPE", "cannotRun"],
    ["AGENT_NO_ICMP", "noIcmp"],
    ["AGENT_CANNOT_READ_SECRETS", "secrets"],
  ])("offers an editor to change where it runs on %s, not a viewer", (code, key) => {
    render(<CheckAgentNotice org="acme" check={warned(code)} isAdmin={false} />);
    expect(screen.getByTestId(`check-agent-change-${key}`).textContent).toBe("Change where it runs");
    cleanup();

    render(<CheckAgentNotice org="acme" check={warned(code, { canEdit: false })} isAdmin={false} />);
    expect(screen.getByTestId(`check-agent-warning-${key}`)).toBeTruthy();
    expect(screen.queryByTestId(`check-agent-change-${key}`)).toBeNull();
  });

  it("offers an editor to change where it runs when the agent is away, not a viewer", () => {
    const away = check({ ...umbrel, status: "offline" });
    render(<CheckAgentNotice org="acme" check={away} isAdmin={false} />);
    expect(screen.getByTestId("check-agent-change-away")).toBeTruthy();
    cleanup();

    render(<CheckAgentNotice org="acme" check={{ ...away, canEdit: false }} isAdmin={false} />);
    expect(screen.queryByTestId("check-agent-change-away")).toBeNull();
  });

  it("offers no change for the monitor warning", () => {
    render(<CheckAgentNotice org="acme" check={warned("AGENT_NOT_MONITORED")} isAdmin />);
    expect(screen.queryByRole("link", { name: "Change where it runs" })).toBeNull();
    expect(screen.queryByTestId("check-agent-change-notMonitored")).toBeNull();
  });

  it.each([
    ["AGENT_CANNOT_RUN_TYPE", "cannotRun", "umbrel cannot run this type of check, so it has no data."],
    ["AGENT_NO_ICMP", "noIcmp", "umbrel cannot send ICMP pings, so the check has no data."],
  ])("speaks in the present on a stale check (%s)", (code, key, text) => {
    render(<CheckAgentNotice org="acme" check={warned(code, { status: "stale" })} isAdmin />);
    expect(screen.getByTestId(`check-agent-warning-${key}`).textContent).toContain(text);
    cleanup();

    render(<CheckAgentNotice org="acme" check={warned(code, { status: "up" })} isAdmin />);
    expect(screen.getByTestId(`check-agent-warning-${key}`).textContent).toContain("will not run there");
  });

  it("shows nothing for any agent", () => {
    const { container } = render(<CheckAgentNotice org="acme" check={check()} isAdmin />);
    expect(container.textContent).toBe("");
  });
});
