/**
 * @vitest-environment jsdom
 *
 * The cells every page that lists agents shares.
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@/i18n";
import type { AgentInfo, SystemWorker } from "@/api/hooks";
import { AgentPresence, AgentSystem, AgentVersion } from "./agent-cells";

afterEach(cleanup);

const worker: SystemWorker = {
  uid: "u",
  kind: "org-agent",
  name: "paris",
  slug: "paris",
  region: "@paris",
  version: "0.80.0",
  versionPinned: false,
  versionSupported: true,
  outdated: false,
  minVersion: "0.62.0",
  online: true,
  lastSeenAt: new Date().toISOString(),
  system: { os: "linux", arch: "arm64" },
};

const board: SystemWorker = {
  ...worker,
  version: "0.4.0",
  system: null,
  description: { device: "Acme Board", software: "esp32-agent", checkTypes: [], capabilities: [] },
};

describe("AgentVersion", () => {
  it("compares a SolidPing agent with the server", () => {
    render(<AgentVersion agent={worker} idPrefix="worker" serverVersion="0.81.0" />);
    expect(screen.getByTestId("worker-version-u").getAttribute("data-agent-version")).toBe("drifted");
    expect(screen.queryByTestId("worker-software-u")).toBeNull();
  });

  it("names another program and does not compare its version", () => {
    render(<AgentVersion agent={board} idPrefix="worker" serverVersion="0.81.0" />);
    expect(screen.getByTestId("worker-software-u").textContent).toBe("esp32-agent");
    expect(screen.getByTestId("worker-version-u").getAttribute("data-agent-version")).toBe("match");
  });
});

describe("AgentSystem", () => {
  it("shows the device of a board, without an unknown system", () => {
    render(<AgentSystem agent={board} idPrefix="worker" />);
    expect(screen.getByTestId("worker-device-u").textContent).toBe("Acme Board");
    expect(screen.queryByTestId("worker-system-u")).toBeNull();
  });

  it("shows the system of another agent", () => {
    render(<AgentSystem agent={worker} idPrefix="worker" />);
    expect(screen.getByTestId("worker-system-u").textContent).toBe("linux/arm64");
  });
});

describe("AgentPresence", () => {
  it("says whether the agent is online", () => {
    render(<AgentPresence agent={worker} idPrefix="worker" />);
    expect(screen.getByTestId("worker-online-u").textContent).toBe("Online");
    cleanup();

    render(<AgentPresence agent={{ ...worker, online: false, lastSeenAt: null }} idPrefix="worker" />);
    expect(screen.getByTestId("worker-online-u").textContent).toBe("Offline");
    expect(screen.getByTestId("worker-last-seen-u").textContent).toBe("never");
  });

  it("gives no connection state to a revoked agent", () => {
    const revoked: AgentInfo = {
      uid: "u", name: "paris", region: "@paris", fingerprint: "fp", enrolledAt: "2026-12-01T00:00:00Z",
      status: "revoked", online: false,
    };
    render(<AgentPresence agent={revoked} idPrefix="agent" />);
    expect(screen.queryByTestId("agent-online-u")).toBeNull();
    expect(screen.getByTestId("agent-last-seen-u")).toBeTruthy();
  });
});
