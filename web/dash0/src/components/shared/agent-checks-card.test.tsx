/**
 * @vitest-environment jsdom
 *
 * Spec 2026-12-28-01: the agent page says when it lists only a part of the
 * checks that run on the agent.
 */
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import i18n from "@/i18n";
import type { AgentInfo } from "@/api/hooks";
import { AgentChecksCard } from "./agent-checks";

const mocks = vi.hoisted(() => ({ useChecks: vi.fn() }));

vi.mock("@/api/hooks", () => ({
  useAgents: () => ({ data: [] }),
  useChecks: mocks.useChecks,
  useKeepChecksOnAgent: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useMoveAgentChecks: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: ReactNode }) => <a>{children}</a>,
}));

function renderCard(listed: number, total: number) {
  mocks.useChecks.mockReturnValue({ data: Array.from({ length: listed }, (_, i) => ({ uid: `c${i}`, name: `c${i}` })) });
  render(
    <AgentChecksCard
      org="acme"
      agent={{ uid: "u-umbrel", name: "umbrel", region: "@office", dedicatedChecks: total } as AgentInfo}
    />,
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(cleanup);

describe("AgentChecksCard", () => {
  it("says how many of the checks it lists when there are more than a page", () => {
    renderCard(100, 130);
    expect(screen.getByTestId("agent-checks-count").textContent).toBe("130 checks only run on this agent");
    expect(screen.getByTestId("agent-checks-shown").textContent).toBe("100 of 130 checks shown");
  });

  it("says nothing more when every check is listed", () => {
    renderCard(100, 100);
    expect(screen.queryByTestId("agent-checks-shown")).toBeNull();
    cleanup();

    renderCard(2, 2);
    expect(screen.queryByTestId("agent-checks-shown")).toBeNull();
  });
});
