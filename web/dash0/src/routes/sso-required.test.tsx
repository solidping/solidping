/**
 * @vitest-environment jsdom
 *
 * The screen of a session refused by an org that requires single sign-on (spec
 * 2026-12-30-02): it offers the providers of that org, and only of that org.
 */
import type { ComponentType, PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@/i18n";

const search = vi.hoisted(() => ({
  current: { org: "acme", returnTo: "/orgs/acme/checks" } as { org?: string; returnTo?: string },
}));

vi.mock("@tanstack/react-router", () => ({
  createFileRoute: () => (options: Record<string, unknown>) => ({
    options,
    useSearch: () => search.current,
  }),
  Navigate: ({ to }: { to: string }) => <div data-testid="navigate">{to}</div>,
  Link: ({ children, params, ...props }: PropsWithChildren<{ params: { org: string } }>) => (
    <a {...props} href={`/orgs/${params.org}`}>
      {children}
    </a>
  ),
}));

vi.mock("@/components/layout/auth-split-layout", () => ({
  AuthSplitLayout: ({ children }: PropsWithChildren) => <div>{children}</div>,
}));

const auth = vi.hoisted(() => ({ current: {} as Record<string, unknown> }));
vi.mock("@/contexts/AuthContext", () => ({ useAuth: () => auth.current }));

const startOAuthLogin = vi.hoisted(() => vi.fn());
vi.mock("@/lib/login-destination", () => ({ startOAuthLogin }));

vi.mock("@/api/client", () => ({
  getToken: () => "token",
  safeReturnTo: (value?: string) => value,
}));

import { Route } from "./sso-required";

const Page = (Route as unknown as { options: { component: ComponentType } }).options.component;
const logout = vi.fn(() => Promise.resolve());

beforeEach(() => {
  startOAuthLogin.mockReset();
  logout.mockClear();
  search.current = { org: "acme", returnTo: "/orgs/acme/checks" };
  auth.current = {
    isLoading: false,
    logout,
    user: {
      ssoRequired: [
        { name: "Acme ID", type: "oidc" },
        { name: "LDAP", type: "ldap" },
      ],
    },
    sessionOrganization: { slug: "acme" },
    organizations: [
      { slug: "acme", name: "Acme" },
      { slug: "home", name: "Home" },
    ],
  };
});

afterEach(() => cleanup());

describe("single sign-on required screen", () => {
  it("starts the sign-in with the org's provider and keeps the destination", () => {
    render(<Page />);
    fireEvent.click(screen.getByTestId("sso-required-oidc"));
    expect(startOAuthLogin).toHaveBeenCalledWith({
      org: "acme",
      providerType: "oidc",
      returnTo: "/orgs/acme/checks",
    });
    expect(logout).not.toHaveBeenCalled();
  });

  it("signs out before the login form, for LDAP and for the owners' fallback", async () => {
    render(<Page />);
    fireEvent.click(screen.getByTestId("sso-required-ldap"));
    await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByTestId("sso-required-other-way"));
    await waitFor(() => expect(logout).toHaveBeenCalledTimes(2));
    expect(startOAuthLogin).not.toHaveBeenCalled();
  });

  it("links the user's other organizations, not the one that refused", () => {
    render(<Page />);
    expect(screen.getByTestId("sso-required-org-home")).toBeTruthy();
    expect(screen.queryByTestId("sso-required-org-acme")).toBeNull();
  });

  it("does not offer another org's providers", () => {
    auth.current = { ...auth.current, sessionOrganization: { slug: "home" } };
    render(<Page />);
    expect(screen.queryByTestId("sso-required-oidc")).toBeNull();
    expect(screen.getByTestId("sso-required-sign-in")).toBeTruthy();
  });

  it("sends a managed account to its provider, without an org and without another way", () => {
    search.current = {};
    auth.current = {
      ...auth.current,
      sessionOrganization: undefined,
      user: {
        managedBy: { domain: "acme.com", organization: "Acme", provider: "Acme ID", refused: true },
        ssoRequired: [{ name: "Acme ID", type: "org", loginUrl: "/api/v1/auth/sso/c1/login" }],
      },
    };
    render(<Page />);
    expect(screen.getByTestId("sso-required-subtitle").textContent).toContain("acme.com");
    // Every organization refuses this session: none is offered.
    expect(screen.queryByTestId("sso-required-org-home")).toBeNull();
    fireEvent.click(screen.getByTestId("sso-required-org"));
    expect(startOAuthLogin).toHaveBeenCalledWith(
      expect.objectContaining({ org: "", loginUrl: "/api/v1/auth/sso/c1/login" }),
    );
  });

  it("goes to the login page without an org", () => {
    search.current = {};
    render(<Page />);
    expect(screen.getByTestId("navigate").textContent).toBe("/login");
  });
});
