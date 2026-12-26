/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@/i18n";
import { AgentUptime } from "./agent-uptime";

afterEach(cleanup);

const twoHoursAgo = () => new Date(Date.now() - 2 * 3600 * 1000 - 5000).toISOString();

describe("AgentUptime", () => {
  it("shows the uptime, and the reason of an ordinary start on hover only", () => {
    render(<AgentUptime online startedAt={twoHoursAgo()} startReason="power-on" data-testid="up" />);
    expect(screen.getByTestId("up").textContent).toBe("Up 2h 0m");
    expect(screen.getByTestId("up").title).toMatch(/^Started .*\nReason: power-on$/);
  });

  it("shows a crash without hovering", () => {
    render(<AgentUptime online startedAt={twoHoursAgo()} startReason="crash" data-testid="up" />);
    expect(screen.getByTestId("up").textContent).toBe("Up 2h 0m · crash");
  });

  it("gives no reason when the agent knows none", () => {
    render(<AgentUptime online startedAt={twoHoursAgo()} startReason="unknown" data-testid="up" />);
    expect(screen.getByTestId("up").title).not.toContain("Reason");
  });

  it("shows nothing offline, or when it was not reported", () => {
    render(<AgentUptime online={false} startedAt={twoHoursAgo()} data-testid="up" />);
    render(<AgentUptime online data-testid="up" />);
    expect(screen.queryByTestId("up")).toBeNull();
  });
});
