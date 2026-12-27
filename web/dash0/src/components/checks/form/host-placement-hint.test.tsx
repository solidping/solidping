/**
 * @vitest-environment jsdom
 *
 * The form tells, before the submit, that a host check needs a private
 * location where the server restricts it (SaaS), and stays quiet elsewhere.
 */
import type { ComponentProps, ReactNode } from "react";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { localizeFieldError, PLACEMENT_RULES } from "@/hooks/use-check-validation";
import { HostPlacementHint } from "./host-placement-hint";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, "data-testid": testId }: { children: ReactNode; "data-testid"?: string }) => (
    <a data-testid={testId}>{children}</a>
  ),
}));

afterEach(cleanup);

const SHARED = { slug: "eu-west", emoji: "", name: "EU West" };
const PRIVATE = { slug: "@office", emoji: "", name: "Office", private: true };

function renderHint(props: Partial<ComponentProps<typeof HostPlacementHint>> = {}) {
  render(
    <HostPlacementHint
      org="acme"
      type="host"
      checkTypeInfo={{ advisory: "private locations only" }}
      availableRegions={[SHARED, PRIVATE]}
      privateRegionsOnly={false}
      canManageLocations
      {...props}
    />,
  );
  return screen.queryByTestId("check-host-placement-hint");
}

const link = () => screen.queryByTestId("check-host-private-locations-link");

describe("HostPlacementHint", () => {
  it("asks for a private location when the org has one", () => {
    expect(renderHint()?.textContent).toContain("select one of your private locations");
    expect(link()).toBeNull();
  });

  it("links to the private locations page when the org has none", () => {
    expect(renderHint({ availableRegions: [SHARED] })?.textContent).toContain("has none yet");
    expect(link()).not.toBeNull();
  });

  it("gives no link to a member who cannot open that page", () => {
    expect(renderHint({ availableRegions: [SHARED], canManageLocations: false })).not.toBeNull();
    expect(link()).toBeNull();
  });

  it.each([
    ["the check only runs from private locations", { privateRegionsOnly: true }],
    ["the server does not restrict the type (self-hosted)", { checkTypeInfo: {} }],
    ["the type is another one", { type: "docker" }],
    ["the regions are still loading", { availableRegions: undefined }],
  ])("is absent when %s", (_, props) => {
    expect(renderHint(props)).toBeNull();
  });
});

describe("hostPrivateOnly rule", () => {
  it("shows the server's refusal in the UI language, without a field name", () => {
    expect(PLACEMENT_RULES.has("hostPrivateOnly")).toBe(true);
    const finding = { name: "regions", message: "server text", rule: "hostPrivateOnly" };
    expect(localizeFieldError(finding).message).toBe(
      i18n.t("checks:validation.placement.hostPrivateOnly"),
    );
  });
});
