/**
 * @vitest-environment jsdom
 *
 * On the hosted service, provisioning needs a verified domain. Without one, the
 * card says so in place of the token form, and keeps what ends a connection.
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import "@/i18n";
import type { ScimConnection } from "@/api/hooks";
import { ScimCard } from "./scim-card";

afterEach(cleanup);

const connection: ScimConnection = {
  available: true,
  enabled: false,
  baseUrl: "https://solidping.acme.com/api/v1/orgs/acme/scim/v2",
  users: 0,
  groups: 0,
  tokens: [],
};

const connected: ScimConnection = {
  ...connection,
  enabled: true,
  tokens: [{ uid: "token-1", name: "Okta", createdAt: "2026-12-31T00:00:00Z" }],
};

function renderCard(data: ScimConnection) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  client.setQueryData(["scim", "acme"], data);
  render(
    <QueryClientProvider client={client}>
      <ScimCard org="acme" />
    </QueryClientProvider>,
  );
}

const hint = () => screen.queryByTestId("scim-needs-domain")?.textContent ?? null;

describe("ScimCard", () => {
  it("creates a token when the organization can connect its provider", () => {
    renderCard(connection);

    expect(screen.queryByTestId("scim-create")).not.toBeNull();
    expect(hint()).toBeNull();
  });

  it("asks for a verified domain first", () => {
    renderCard({ ...connection, available: false });

    expect(hint()).toContain("Verify a domain first");
    expect(screen.queryByTestId("scim-create")).toBeNull();
  });

  it("keeps a connection that lost its domain, without new tokens", () => {
    renderCard({ ...connected, available: false });

    expect(hint()).toContain("can still remove people");
    expect(screen.queryByTestId("scim-create")).toBeNull();
    expect(screen.queryByTestId("scim-token-revoke")).not.toBeNull();
    expect(screen.queryByTestId("scim-disconnect")).not.toBeNull();
  });

  it("says one thing when it has neither a domain nor a token", () => {
    renderCard({ ...connected, available: false, tokens: [] });

    expect(hint()).not.toBeNull();
    expect(screen.queryByTestId("scim-no-token")).toBeNull();
  });
});
