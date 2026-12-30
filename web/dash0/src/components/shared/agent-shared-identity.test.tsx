/**
 * @vitest-environment jsdom
 *
 * Two live processes with one agent identity (spec 2026-12-30-01): a badge on
 * the agent's row and an alert on its page, only while the server says so.
 */
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import "@/i18n";

import type { AgentInfo } from "@/api/hooks";
import { AgentSharedIdentityAlert, AgentSharedIdentityBadge } from "./agent-shared-identity";

afterEach(cleanup);

const agent = (identitySharedSince?: string | null) =>
  ({ uid: "u-1", name: "paris-dc1", status: "active", identitySharedSince }) as AgentInfo;

function renderBoth(row: AgentInfo) {
  render(
    <>
      <AgentSharedIdentityBadge agent={row} />
      <AgentSharedIdentityAlert agent={row} />
    </>,
  );
}

describe("shared agent identity", () => {
  it("shows the badge and the alert, with its docs link", () => {
    renderBoth(agent("2026-12-30T10:00:00Z"));

    expect(screen.getByTestId("agent-shared-identity-badge-u-1").textContent).toBe("Shared identity");
    expect(screen.getByTestId("agent-shared-identity-alert").textContent).toContain(
      "Two processes use the identity of this agent. Stop one of them, or enroll it separately so that it gets its own keys.",
    );

    const href = screen.getByTestId("agent-shared-identity-docs-link").getAttribute("href") ?? "";
    const [page, anchor] = href.replace("https://docs.solidping.io/", "").split("#");
    const markdown = readFileSync(join(import.meta.dirname, "../../../../docs/docs", `${page}.md`), "utf8");
    expect(markdown).toContain(`{#${anchor}}`);
  });

  it.each([null, undefined])("shows nothing when the identity is not shared (%s)", (since) => {
    renderBoth(agent(since));

    expect(screen.queryByTestId("agent-shared-identity-badge-u-1")).toBeNull();
    expect(screen.queryByTestId("agent-shared-identity-alert")).toBeNull();
  });
});
