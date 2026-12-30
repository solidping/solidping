/**
 * @vitest-environment jsdom
 *
 * The appearance page in the live demo: a visitor tries themes and CSS in the
 * preview, but no save is offered, since the server can only refuse it. And
 * when a save is refused anyway, api/client.ts has already said why, so the
 * page adds no "Failed to save" toast.
 */
import type { ComponentType, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@/i18n";
import { ApiError } from "@/api/client";
import { Route } from "./$org/status-pages.$statusPageUid.appearance";

const mock = vi.hoisted(() => ({
  isDemo: false,
  mutateAsync: vi.fn(),
  toast: { error: vi.fn(), success: vi.fn() },
}));

vi.mock("sonner", () => ({ toast: mock.toast }));
vi.mock("@/contexts/AuthContext", () => ({
  useAuth: () => ({ user: { isDemo: mock.isDemo } }),
}));
vi.mock("@tanstack/react-router", () => ({
  createFileRoute: () => (options: Record<string, unknown>) => ({
    options,
    useParams: () => ({ org: "acme", statusPageUid: "u1" }),
  }),
  useNavigate: () => vi.fn(),
  Link: ({ children }: { children?: ReactNode }) => <a>{children}</a>,
}));
vi.mock("@/api/hooks", async (importOriginal) => {
  const page = { uid: "u1", name: "Acme", slug: "acme", settings: {} };
  return {
    ...(await importOriginal<Record<string, unknown>>()),
    useStatusPage: () => ({ data: page, isLoading: false, error: null, refetch: () => {} }),
    useUpdateStatusPage: () => ({ mutateAsync: mock.mutateAsync, isPending: false }),
  };
});
vi.mock("@/components/shared/status-page-badge-card", () => ({ StatusPageBadgeCard: () => null }));
vi.mock("@/components/shared/status-page-widget-card", () => ({ StatusPageWidgetCard: () => null }));

const Page = (Route as unknown as { options: { component: ComponentType } }).options.component;

/** Makes both drafts dirty, as a visitor trying things does. */
function openAndEdit() {
  render(<Page />);
  fireEvent.click(screen.getByTestId("theme-presets").querySelectorAll("button")[1]);
  fireEvent.change(screen.getByTestId("custom-css-input"), {
    target: { value: ":root { --brand: red; }" },
  });
}

beforeEach(() => {
  mock.isDemo = false;
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("status page appearance", () => {
  it("replaces the save buttons with the reason in the demo", () => {
    mock.isDemo = true;
    openAndEdit();

    for (const id of ["theme-save", "theme-reset", "custom-css-save"]) {
      expect(screen.queryByTestId(id)).toBeNull();
    }
    for (const id of ["theme-save-demo-note", "custom-css-save-demo-note"]) {
      expect(screen.getByTestId(id).textContent).toContain("Read-only in the demo");
    }
  });

  it("keeps the save buttons, without a note, for an ordinary session", () => {
    openAndEdit();

    for (const id of ["theme-save", "theme-reset", "custom-css-save"]) {
      expect(screen.getByTestId(id)).toHaveProperty("disabled", false);
    }
    expect(screen.queryByTestId("theme-save-demo-note")).toBeNull();
    expect(screen.queryByTestId("custom-css-save-demo-note")).toBeNull();
  });

  describe.each(["theme-save", "theme-reset", "custom-css-save"])("%s", (id) => {
    it.each([
      { code: "DEMO_READ_ONLY", status: 403, toasts: 0 },
      { code: "INTERNAL_ERROR", status: 500, toasts: 1 },
    ])("shows $toasts toast(s) of its own on $code", async ({ code, status, toasts }) => {
      mock.mutateAsync.mockRejectedValue(new ApiError("Refused", code, undefined, status));
      openAndEdit();
      fireEvent.click(screen.getByTestId(id));

      await waitFor(() => expect(mock.mutateAsync).toHaveBeenCalledTimes(1));
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(mock.toast.error).toHaveBeenCalledTimes(toasts);
    });
  });
});
