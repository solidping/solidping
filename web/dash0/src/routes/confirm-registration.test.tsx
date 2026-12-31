/**
 * @vitest-environment jsdom
 *
 * The confirmation of a sign-up: the password asked in another browser (spec
 * 2026-12-31-05), and the domain that became managed since (spec 2026-12-31-01).
 */
import type { ComponentType, PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@/i18n";

vi.mock("@tanstack/react-router", () => ({
  createFileRoute: () => (options: Record<string, unknown>) => ({
    options,
    useParams: () => ({ token: "tok" }),
  }),
  useNavigate: () => vi.fn(),
  Link: ({ children }: PropsWithChildren) => <a>{children}</a>,
}));

vi.mock("@/components/layout/auth-split-layout", () => ({
  AuthSplitLayout: ({ children }: PropsWithChildren) => <div>{children}</div>,
}));

vi.mock("@/contexts/AuthContext", () => ({ useAuth: () => ({ refreshUser: vi.fn() }) }));

const mutateAsync = vi.hoisted(() => vi.fn());
vi.mock("@/api/hooks", () => ({
  useConfirmRegistration: () => ({ mutateAsync, isPending: false }),
}));

import { ApiError } from "@/api/client";
import { Route } from "./confirm-registration.$token";

const Page = (Route as unknown as { options: { component: ComponentType } }).options.component;

const passwordRequired = () =>
  new ApiError("Password", "REGISTRATION_PASSWORD_REQUIRED", undefined, 403);
const managed = () =>
  new ApiError("Managed", "SSO_SIGN_IN_REQUIRED", undefined, 403, undefined, undefined, undefined, {
    name: "Acme SSO",
    type: "org",
    loginUrl: "/api/v1/auth/sso/c1/login",
  });

beforeEach(() => {
  mutateAsync.mockReset();
});
afterEach(cleanup);

async function typePassword() {
  fireEvent.change(await screen.findByTestId("confirm-password-input"), {
    target: { value: "a-password" },
  });
  fireEvent.submit(screen.getByTestId("confirm-password-form"));
}

describe("confirm a registration", () => {
  it("offers the provider of a managed domain in the browser that signed up", async () => {
    mutateAsync.mockRejectedValueOnce(managed());
    render(<Page />);

    expect((await screen.findByTestId("provider-sign-in")).textContent).toContain("Acme SSO");
  });

  it("offers it after the password too, instead of asking for it again", async () => {
    mutateAsync.mockRejectedValueOnce(passwordRequired()).mockRejectedValueOnce(managed());
    render(<Page />);
    await typePassword();

    expect((await screen.findByTestId("provider-sign-in")).textContent).toContain("Acme SSO");
    expect(screen.queryByTestId("confirm-password-form")).toBeNull();
    expect(mutateAsync).toHaveBeenLastCalledWith({ token: "tok", password: "a-password" });
  });

  it("keeps the form after a wrong password (positive control)", async () => {
    mutateAsync.mockRejectedValue(passwordRequired());
    render(<Page />);
    await typePassword();

    expect(await screen.findByTestId("confirm-password-error")).toBeTruthy();
    expect(screen.getByTestId("confirm-password-form")).toBeTruthy();
    expect(screen.queryByTestId("provider-sign-in")).toBeNull();
  });
});
