/**
 * @vitest-environment jsdom
 *
 * An owner whose session an org refuses cannot add a second factor (spec
 * 2026-12-31-03): the dialogs say so and lead to that org's sign-in.
 */
import type { PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@/i18n";
import { ApiError } from "@/api/client";

vi.mock("@tanstack/react-router", () => ({
  Link: ({
    children,
    to,
    search,
    ...props
  }: PropsWithChildren<{ to: string; search: Record<string, string> }>) => (
    <a {...props} href={`${to}?${new URLSearchParams(search).toString()}`}>
      {children}
    </a>
  ),
}));

vi.mock("@/contexts/AuthContext", () => ({
  useAuth: () => ({
    logout: vi.fn(),
    organizations: [{ slug: "acme", name: "Acme" }, { slug: "home" }],
    sessionOrganization: { slug: "home" },
  }),
}));

const api = vi.hoisted(() => ({ setup2FA: vi.fn(), confirm2FA: vi.fn() }));
vi.mock("@/api/twofa", () => api);

import { ReauthPasswordForm } from "./reauth";
import { TOTPSetupDialog } from "./TOTPSetupDialog";

const refusal = (orgSlug?: string) =>
  new ApiError("server text", "SSO_REQUIRED", undefined, 403, undefined, undefined, orgSlug);

const signInTarget = () => {
  const href = screen.getByTestId("sso-enrollment-sign-in").getAttribute("href") ?? "";
  return new URL(href, "http://localhost");
};

beforeEach(() => {
  api.setup2FA.mockReset();
  api.confirm2FA.mockReset();
});

afterEach(cleanup);

describe("second factor refused by an org that requires single sign-on", () => {
  const submitPassword = async (onSubmit: () => Promise<void>) => {
    render(<ReauthPasswordForm testIdPrefix="2fa" onSubmit={onSubmit} onCancel={() => {}} />);
    fireEvent.change(screen.getByTestId("2fa-current-password"), { target: { value: "secret" } });
    fireEvent.click(screen.getByTestId("2fa-reauth-continue"));
    return screen.findByTestId("sso-enrollment-required");
  };

  it("names the org that refuses and leads to its sign-in, not the current org's", async () => {
    const alert = await submitPassword(() => Promise.reject(refusal("acme")));
    expect(alert.textContent).toContain("Acme requires single sign-on");
    expect(alert.textContent).not.toContain("server text");
    expect(screen.queryByTestId("2fa-reauth-error")).toBeNull();

    const target = signInTarget();
    expect(target.pathname).toBe("/sso-required");
    expect(target.searchParams.get("org")).toBe("acme");
    expect(target.searchParams.get("returnTo")).toMatch(/\/orgs\/acme\/account\/security$/);
  });

  it.each([["an org the super admin is not in", "elsewhere"], ["an unknown org", undefined]])(
    "falls back to the current org for %s",
    async (_name, slug) => {
      const alert = await submitPassword(() => Promise.reject(refusal(slug)));
      expect(alert.textContent).toContain("An organization you can manage requires single sign-on");
      expect(signInTarget().searchParams.get("org")).toBe("home");
    },
  );

  it("keeps the ordinary error for another refusal (positive control)", async () => {
    render(
      <ReauthPasswordForm
        testIdPrefix="2fa"
        onSubmit={() => Promise.reject(new ApiError("Denied", "FORBIDDEN", undefined, 403))}
        onCancel={() => {}}
      />,
    );
    fireEvent.change(screen.getByTestId("2fa-current-password"), { target: { value: "secret" } });
    fireEvent.click(screen.getByTestId("2fa-reauth-continue"));
    expect((await screen.findByTestId("2fa-reauth-error")).textContent).toContain("Denied");
    expect(screen.queryByTestId("sso-enrollment-required")).toBeNull();
  });

  it("shows it when an account without a password opens the authenticator setup", async () => {
    api.setup2FA.mockRejectedValue(refusal("acme"));
    render(<TOTPSetupDialog open hasPassword={false} onClose={() => {}} onComplete={() => {}} />);
    expect(await screen.findByTestId("sso-enrollment-required")).toBeTruthy();
  });

  it("shows it when the requirement was turned on before the code", async () => {
    api.setup2FA.mockResolvedValue({ secret: "JBSWY3DPEHPK3PXP", uri: "", setupToken: "st" });
    api.confirm2FA.mockRejectedValue(refusal("acme"));
    render(<TOTPSetupDialog open hasPassword={false} onClose={() => {}} onComplete={() => {}} />);
    fireEvent.change(await screen.findByTestId("2fa-setup-code"), { target: { value: "123456" } });
    fireEvent.click(screen.getByTestId("2fa-setup-confirm"));
    expect(await screen.findByTestId("sso-enrollment-required")).toBeTruthy();
  });
});
