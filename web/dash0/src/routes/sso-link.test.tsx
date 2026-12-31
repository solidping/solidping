/**
 * @vitest-environment jsdom
 *
 * The page where a member from outside the domains of an organization links
 * their account to its identity provider (spec 2026-12-31-01).
 */
import type { ComponentType, PropsWithChildren } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@/i18n";

vi.mock("@tanstack/react-router", () => ({
  createFileRoute: () => (options: Record<string, unknown>) => ({ options }),
  Link: ({ children, to, ...props }: PropsWithChildren<{ to: string }>) => (
    <a {...props} href={to}>
      {children}
    </a>
  ),
}));

vi.mock("@/components/layout/auth-split-layout", () => ({
  AuthSplitLayout: ({ children }: PropsWithChildren) => <div>{children}</div>,
}));

const auth = vi.hoisted(() => ({ current: {} as Record<string, unknown> }));
vi.mock("@/contexts/AuthContext", () => ({ useAuth: () => auth.current }));

const signInAgain = vi.hoisted(() => vi.fn(() => Promise.resolve()));
vi.mock("@/lib/sign-in-again", () => ({ useSignInAgain: () => signInAgain }));

const api = vi.hoisted(() => ({ getSSOLink: vi.fn(), confirmSSOLink: vi.fn() }));
vi.mock("@/api/sso-link", () => api);

import { ApiError } from "@/api/client";
import { DASH_BASE } from "@/lib/base-path";
import { Route } from "./sso-link";

const Page = (Route as unknown as { options: { component: ComponentType } }).options.component;

const LINK = {
  organization: { slug: "acme", name: "Acme" },
  provider: "Acme ID",
  email: "dana@home.example",
};
const SESSION = {
  user: { uid: "1", email: LINK.email, role: "user" },
  accessToken: "token",
  organization: { uid: "o1", slug: "acme" },
};

const apiError = (status: number, code: string, message: string) =>
  Object.assign(Object.create(ApiError.prototype), { status, code, message });

const applyLoginResponse = vi.fn();
const replace = vi.fn();

function open(user: object | null) {
  auth.current = { user, isLoading: false, applyLoginResponse };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

  render(
    <QueryClientProvider client={client}>
      <Page />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  api.getSSOLink.mockReset().mockResolvedValue(LINK);
  api.confirmSSOLink.mockReset().mockResolvedValue(SESSION);
  applyLoginResponse.mockReset().mockResolvedValue({ loginAction: "", organizations: [] });
  signInAgain.mockClear();
  replace.mockReset();
  vi.stubGlobal("location", { ...window.location, replace });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("the page that confirms a link", () => {
  it("says who asks, for which account, and what the link opens", async () => {
    open({ email: "Dana@home.example" });

    const description = await screen.findByTestId("sso-link-description");
    for (const text of ["Acme ID", "Acme", LINK.email]) {
      expect(description.textContent).toContain(text);
    }
    expect(screen.getByTestId("sso-link-effect").textContent).toContain("Acme");
    expect(api.confirmSSOLink).not.toHaveBeenCalled();
  });

  it.each([
    ["nobody is signed in", null],
    ["another account is", { email: "bob@acme.com" }],
    [
      "the session comes from another organization's provider",
      { email: LINK.email, limitedTo: { slug: "other", organization: "Other", provider: "Other ID" } },
    ],
  ])("asks for the usual sign-in when %s", async (_, user) => {
    open(user);

    fireEvent.click(await screen.findByTestId("sso-link-sign-in"));
    expect(signInAgain).toHaveBeenCalledWith(undefined, `${DASH_BASE}/sso-link`);
    expect(screen.queryByTestId("sso-link-confirm")).toBeNull();
  });

  it("takes the new session, and goes where the sign-in was going", async () => {
    api.confirmSSOLink.mockResolvedValue({ ...SESSION, returnTo: `${DASH_BASE}/orgs/acme/incidents` });
    open({ email: LINK.email });

    fireEvent.click(await screen.findByTestId("sso-link-confirm"));
    await waitFor(() => expect(replace).toHaveBeenCalledWith(`${DASH_BASE}/orgs/acme/incidents`));
    expect(applyLoginResponse).toHaveBeenCalledWith(expect.objectContaining({ accessToken: "token" }));
    // The link is spent: it is not read again.
    expect(api.getSSOLink).toHaveBeenCalledTimes(1);
  });

  it("opens the organization without a destination of its own", async () => {
    open({ email: LINK.email });

    fireEvent.click(await screen.findByTestId("sso-link-confirm"));
    await waitFor(() => expect(replace).toHaveBeenCalledWith(`${DASH_BASE}/orgs/acme`));
  });

  it("leaves the way to the second factor alone", async () => {
    applyLoginResponse.mockResolvedValue({ twoFactorEnrollmentRequired: true });
    open({ email: LINK.email });

    fireEvent.click(await screen.findByTestId("sso-link-confirm"));
    await waitFor(() => expect(applyLoginResponse).toHaveBeenCalled());
    expect(replace).not.toHaveBeenCalled();
  });

  it("goes back to the provider for a mobile app", async () => {
    api.confirmSSOLink.mockResolvedValue({ continueUrl: "/api/v1/auth/sso/c1/login?redirect_uri=x" });
    open({ email: LINK.email });

    fireEvent.click(await screen.findByTestId("sso-link-confirm"));
    await waitFor(() =>
      expect(replace).toHaveBeenCalledWith("/api/v1/auth/sso/c1/login?redirect_uri=x"),
    );
    expect(applyLoginResponse).not.toHaveBeenCalled();
  });

  it("gives the reference of a refusal", async () => {
    api.confirmSSOLink.mockRejectedValue(apiError(403, "SSO_REFUSED", "REF-42"));
    open({ email: LINK.email });

    fireEvent.click(await screen.findByTestId("sso-link-confirm"));
    const error = await screen.findByTestId("sso-link-error");
    expect(error.textContent).toContain("REF-42");
    expect(error.textContent).not.toBe("REF-42");
  });

  it("says that there is nothing to confirm", async () => {
    api.getSSOLink.mockRejectedValue(apiError(404, "NOT_FOUND", "Not found"));
    open(null);

    expect((await screen.findByTestId("sso-link-leave")).getAttribute("href")).toBe("/login");
    expect(screen.queryByTestId("sso-link-sign-in")).toBeNull();
  });

  it("says it too when the link ran out before the confirmation", async () => {
    api.getSSOLink.mockResolvedValueOnce(LINK).mockRejectedValue(apiError(404, "NOT_FOUND", "Not found"));
    api.confirmSSOLink.mockRejectedValue(apiError(404, "NOT_FOUND", "Not found"));
    open({ email: LINK.email });

    fireEvent.click(await screen.findByTestId("sso-link-confirm"));
    expect((await screen.findByTestId("sso-link-leave")).getAttribute("href")).toBe("/");
  });
});
