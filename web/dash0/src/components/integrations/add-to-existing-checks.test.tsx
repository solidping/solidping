/**
 * @vitest-environment jsdom
 *
 * Spec 2026-12-28-03: the integration page's "Existing checks" card, its
 * dialog and the toast action, over a stubbed apiFetch.
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { isValidElement, type ReactNode } from "react";

const mocks = vi.hoisted(() => ({
  apiFetch: vi.fn(),
  navigate: vi.fn(),
  toast: { success: vi.fn(() => "toast-1"), error: vi.fn(), warning: vi.fn(), dismiss: vi.fn() },
}));

vi.mock("@/api/client", async () => ({
  ...(await vi.importActual<typeof import("@/api/client")>("@/api/client")),
  apiFetch: mocks.apiFetch,
}));
vi.mock("sonner", () => ({ toast: mocks.toast }));
vi.mock("@tanstack/react-router", async () => ({
  ...(await vi.importActual<typeof import("@tanstack/react-router")>("@tanstack/react-router")),
  useNavigate: () => mocks.navigate,
  Link: ({ children }: { children: ReactNode }) => <a>{children}</a>,
}));

import "@/i18n";
import { AddToChecksDialog, ExistingChecksCard } from "./add-to-existing-checks";
import { useAddToChecksToast } from "./use-add-to-checks-toast";

/** `has` checks already notify; `readOnly` ones cannot be evaluated. */
function stubApi({
  checks = ["c1", "c2", "c3"],
  has = [] as string[],
  readOnly = [] as string[],
  fail = false,
} = {}) {
  mocks.apiFetch.mockImplementation(async (_path: string, init?: { method?: string; body?: string }) => {
    if (init?.method !== "PATCH") return { data: checks.map((uid) => ({ uid })), pagination: {} };
    const body = JSON.parse(init.body ?? "") as { checkUids: string[]; dryRun?: boolean };
    if (fail && !body.dryRun) throw new Error("boom");
    const skipped = body.checkUids.flatMap((uid) => {
      if (readOnly.includes(uid)) return [{ uid, reason: "read_only" }];
      return has.includes(uid) ? [{ uid, reason: "unchanged" }] : [];
    });
    return {
      dryRun: !!body.dryRun,
      data: body.checkUids.filter((uid) => !skipped.some((s) => s.uid === uid)).map((uid) => ({ uid })),
      skipped,
    };
  });
}

const applied = () =>
  mocks.apiFetch.mock.calls
    .filter(([, init]) => init?.method === "PATCH")
    .map(([, init]) => JSON.parse(init.body as string))
    .filter((body) => !body.dryRun);

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    {children}
  </QueryClientProvider>
);

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("ExistingChecksCard", () => {
  const card = (onAdd = vi.fn()) => {
    render(<ExistingChecksCard org="acme" integrationUid="mail" onAdd={onAdd} />, { wrapper });
    return onAdd;
  };

  it("counts the checks that lack the integration", async () => {
    stubApi({ has: ["c1"] });
    const onAdd = card();

    expect((await screen.findByTestId("integration-existing-checks-summary")).textContent).toBe(
      "2 of 3 checks do not notify this integration.",
    );
    fireEvent.click(screen.getByTestId("integration-add-to-checks-button"));
    expect(onAdd).toHaveBeenCalled();
  });

  it("says when every check notifies it, without a button", async () => {
    stubApi({ has: ["c1", "c2", "c3"] });
    card();

    expect((await screen.findByTestId("integration-existing-checks-summary")).textContent).toBe(
      "Every check notifies this integration.",
    );
    expect(screen.queryByTestId("integration-add-to-checks-button")).toBeNull();
  });

  it.each([
    ["no check", { checks: [] }],
    ["only checks it cannot evaluate", { readOnly: ["c1", "c2", "c3"] }],
  ])("shows nothing with %s", async (_name, stub) => {
    stubApi(stub);
    card();

    await waitFor(() => expect(mocks.apiFetch).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.queryByTestId("integration-existing-checks")).toBeNull();
  });
});

describe("AddToChecksDialog", () => {
  const dialog = () => {
    const onOpenChange = vi.fn();
    render(<AddToChecksDialog org="acme" integrationUid="mail" open onOpenChange={onOpenChange} />, { wrapper });
    return onOpenChange;
  };
  const confirm = () => screen.getByTestId("add-to-checks-confirm") as HTMLButtonElement;

  it("states the count, then adds to the checks that lack it only", async () => {
    stubApi({ has: ["c1"] });
    const onOpenChange = dialog();

    await waitFor(() => expect(confirm().disabled).toBe(false));
    expect(screen.getByTestId("add-to-checks-summary").textContent).toContain("2 of 3 checks");
    fireEvent.click(confirm());

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(applied()).toEqual([{ checkUids: ["c2", "c3"], changes: { integrations: { add: ["mail"] } } }]);
    expect(mocks.toast.success).toHaveBeenCalledWith("Added to 2 checks");
  });

  it("stays open when the write fails", async () => {
    stubApi({ fail: true });
    const onOpenChange = dialog();

    await waitFor(() => expect(confirm().disabled).toBe(false));
    fireEvent.click(confirm());

    await waitFor(() => expect(mocks.toast.error).toHaveBeenCalled());
    expect(onOpenChange).not.toHaveBeenCalled();
  });
});

describe("useAddToChecksToast", () => {
  const announce = (integration: { uid: string; type: "email" | "freebox"; enabled: boolean }) => {
    const { result } = renderHook(() => useAddToChecksToast("acme"), { wrapper });
    result.current("Integration created", integration);
  };
  const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

  it("adds the action when a check lacks it, which opens the dialog on the page", async () => {
    stubApi({ has: ["c1"] });
    announce({ uid: "mail", type: "email", enabled: true });

    await waitFor(() => expect(mocks.toast.success).toHaveBeenCalledTimes(2));
    const options = (mocks.toast.success.mock.calls[1] as unknown[])[1] as { id: string; action: ReactNode };
    expect(options.id).toBe("toast-1");
    expect(isValidElement(options.action)).toBe(true);

    render(<>{options.action}</>);
    fireEvent.click(screen.getByTestId("toast-add-to-checks"));
    expect(mocks.navigate).toHaveBeenCalledWith(
      expect.objectContaining({ params: { org: "acme", integrationUid: "mail" }, search: { addToChecks: true } }),
    );
  });

  it.each([
    ["every check has it", { has: ["c1", "c2", "c3"] }, { uid: "mail", type: "email" as const, enabled: true }],
    ["there is no check", { checks: [] }, { uid: "mail", type: "email" as const, enabled: true }],
    ["it is disabled", {}, { uid: "mail", type: "email" as const, enabled: false }],
    ["it cannot notify", {}, { uid: "box", type: "freebox" as const, enabled: true }],
  ])("keeps the plain toast when %s", async (_name, stub, integration) => {
    stubApi(stub);
    announce(integration);

    await settle();
    expect(mocks.toast.success).toHaveBeenCalledTimes(1);
  });

  it("keeps the plain toast when the count fails", async () => {
    mocks.apiFetch.mockRejectedValue(new Error("boom"));
    announce({ uid: "mail", type: "email", enabled: true });

    await settle();
    expect(mocks.toast.success).toHaveBeenCalledTimes(1);
  });
});
