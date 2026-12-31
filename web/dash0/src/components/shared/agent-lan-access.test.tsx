/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@/i18n";
import type { AgentInfo } from "@/api/hooks";
import { AgentLanAccess, LanAccessMismatch, LanAccessWarning } from "./agent-lan-access";

afterEach(cleanup);

const agent = (name: string, lanAccess: AgentInfo["lanAccess"]): AgentInfo => ({
  uid: name, name, region: "@dc1", fingerprint: "fp", status: "active", enrolledAt: "", online: true, lanAccess,
});

describe("AgentLanAccess", () => {
  it.each([
    [{ mode: "all", networks: [] }, "Every network"],
    [{ mode: "list", networks: ["public"] }, "Internet only"],
    [{ mode: "list", networks: ["public", "10.0.0.0/8"] }, "public, 10.0.0.0/8"],
    [{ mode: "default-all", networks: [] }, "Every network (not chosen yet)"],
    [null, "Not reported"],
  ] as [AgentInfo["lanAccess"], string][])("shows %j", (access, text) => {
    render(<AgentLanAccess agent={agent("acme", access)} data-testid="lan" />);
    expect(screen.getByTestId("lan").textContent).toBe(`Allowed networks: ${text}`);
  });
});

describe("the warnings", () => {
  it("names the agents without a setting, and gives the line to add", () => {
    render(
      <LanAccessWarning
        agents={[agent("open-one", { mode: "default-all", networks: [] }), agent("set-one", { mode: "list", networks: ["public"] })]}
        names
        data-testid="warning"
      />,
    );
    const text = screen.getByTestId("warning").textContent;
    expect(text).toContain("Starting July 1, 2027, you will need to explicitly allow this agent");
    expect(text).toContain("open-one");
    expect(text).not.toContain("set-one");
    expect(screen.getByTestId("warning-setting").textContent).toContain("SP_AGENT_ALLOWED_NETWORKS=all");
  });

  it("says nothing once every agent is configured alike", () => {
    const agents = [agent("a", { mode: "list", networks: ["public"] }), agent("b", { mode: "list", networks: ["public"] })];
    render(<LanAccessWarning agents={agents} data-testid="warning" />);
    render(<LanAccessMismatch agents={agents} />);
    expect(screen.queryByTestId("warning")).toBeNull();
    expect(screen.queryByTestId("lan-access-mismatch")).toBeNull();
  });

  it("names the agents that differ, with the exact line for them", () => {
    render(
      <LanAccessMismatch
        agents={[
          agent("office", { mode: "list", networks: ["192.168.1.0/24", "public"] }),
          agent("cloud", { mode: "list", networks: ["public"] }),
          agent("lab", { mode: "list", networks: ["10.0.0.0/8", "public"] }),
          agent("full", { mode: "list", networks: ["public", "10.0.0.0/8", "192.168.1.0/24"] }),
        ]}
      />,
    );
    expect(screen.getByTestId("lan-access-mismatch-agents").textContent).toBe("Agents to change: office, cloud, lab");
    expect(screen.getByTestId("lan-access-mismatch-setting").querySelector("code")?.textContent).toBe(
      "SP_AGENT_ALLOWED_NETWORKS=public,10.0.0.0/8,192.168.1.0/24",
    );
    expect(screen.getByTestId("lan-access-mismatch").textContent).toContain('"Run on"');
  });
});
