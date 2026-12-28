/**
 * @vitest-environment jsdom
 *
 * Spec 2026-12-28-03: "Integrations…" of the selection bar. The hooks are the
 * real ones over a stubbed apiFetch, so the requests are asserted as sent.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

const mocks = vi.hoisted(() => ({
  apiFetch: vi.fn(),
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}));

vi.mock("@/api/client", async () => ({
  ...(await vi.importActual<typeof import("@/api/client")>("@/api/client")),
  apiFetch: mocks.apiFetch,
}));
vi.mock("sonner", () => ({ toast: mocks.toast }));
vi.mock("@tanstack/react-router", async () => ({
  ...(await vi.importActual<typeof import("@tanstack/react-router")>("@tanstack/react-router")),
  Link: ({ children, ...props }: { children: ReactNode }) => <a data-testid={(props as Record<string, string>)["data-testid"]}>{children}</a>,
}));

import "@/i18n";
import { bulkUpdateChecks } from "@/api/hooks";
import { SetIntegrationsBulkDialog } from "./set-integrations-bulk";

interface PatchBody {
  checkUids: string[];
  changes: { integrations?: { add?: string[]; remove?: string[] } };
  dryRun?: boolean;
}

const INTEGRATIONS = [
  { uid: "mail", type: "email", name: "Ops mail", enabled: true, isDefault: false },
  { uid: "old", type: "discord", name: "Old room", enabled: false, isDefault: false },
  { uid: "box", type: "freebox", name: "Freebox", enabled: true, isDefault: false },
];

type Skip = { uid: string; reason: string };

const patches = () =>
  mocks.apiFetch.mock.calls
    .filter(([, init]) => init?.method === "PATCH")
    .map(([, init]) => JSON.parse(init.body as string) as PatchBody);
const applied = () => patches().filter((body) => !body.dryRun);

function stubApi({
  skipped = [],
  integrations = INTEGRATIONS,
  fail = false,
}: { skipped?: Skip[]; integrations?: typeof INTEGRATIONS; fail?: boolean } = {}) {
  mocks.apiFetch.mockImplementation(async (_path: string, init?: { method?: string; body?: string }) => {
    if (init?.method !== "PATCH") return { data: integrations };
    const body = JSON.parse(init.body ?? "") as PatchBody;
    if (fail && !body.dryRun) throw new Error("boom");
    const out = skipped.filter((s) => body.checkUids.includes(s.uid));
    return {
      dryRun: !!body.dryRun,
      data: body.checkUids.filter((uid) => !out.some((s) => s.uid === uid)).map((uid) => ({ uid })),
      skipped: out,
    };
  });
}

function renderDialog() {
  const onApplied = vi.fn();
  const onOpenChange = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <SetIntegrationsBulkDialog
        org="acme"
        checkUids={["c1", "c2", "c3"]}
        open
        onOpenChange={onOpenChange}
        onApplied={onApplied}
      />
    </QueryClientProvider>,
  );
  return { onApplied, onOpenChange };
}

const confirmButton = () => screen.getByTestId("set-integrations-confirm") as HTMLButtonElement;
const tick = async (uid: string) => fireEvent.click(await screen.findByTestId(`set-integrations-checkbox-${uid}`));
const preview = () => screen.getByTestId("set-integrations-preview").textContent;

beforeEach(() => stubApi());
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("SetIntegrationsBulkDialog", () => {
  it("adds: lists enabled notify integrations only, sends add, says who already has it", async () => {
    stubApi({ skipped: [{ uid: "c1", reason: "unchanged" }, { uid: "c2", reason: "read_only" }] });
    const { onApplied, onOpenChange } = renderDialog();

    await screen.findByTestId("set-integrations-option-mail");
    expect(screen.queryByTestId("set-integrations-option-old")).toBeNull();
    expect(screen.queryByTestId("set-integrations-option-box")).toBeNull();
    expect(confirmButton().disabled).toBe(true);
    expect(screen.queryByTestId("set-integrations-remove-warning")).toBeNull();

    await tick("mail");
    await waitFor(() => expect(confirmButton().disabled).toBe(false));
    expect(preview()).toBe("1 check will be updated. 1 already has it. 1 check will be left untouched.");

    fireEvent.click(confirmButton());
    await waitFor(() => expect(onApplied).toHaveBeenCalled());
    expect(applied()).toEqual([{ checkUids: ["c1", "c2", "c3"], changes: { integrations: { add: ["mail"] } } }]);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(mocks.toast.success).toHaveBeenCalledWith("1 check updated");
    expect(mocks.toast.warning).toHaveBeenCalledWith("1 check was left untouched");
  });

  it("removes: lists disabled ones too, clears the ticks on the switch, warns", async () => {
    stubApi({ skipped: [{ uid: "c1", reason: "unchanged" }, { uid: "c2", reason: "unchanged" }] });
    renderDialog();

    await tick("mail");
    fireEvent.click(screen.getByTestId("set-integrations-mode-remove"));
    expect(screen.queryByTestId("set-integrations-preview")).toBeNull();
    expect(screen.getByTestId("set-integrations-remove-warning")).toBeTruthy();
    expect(screen.queryByTestId("set-integrations-option-box")).toBeNull();

    await tick("old");
    await waitFor(() => expect(confirmButton().disabled).toBe(false));
    expect(preview()).toBe("1 check will be updated. 2 don't have it.");

    fireEvent.click(confirmButton());
    await waitFor(() => expect(applied()).toHaveLength(1));
    expect(applied()[0].changes).toEqual({ integrations: { remove: ["old"] } });
  });

  it("keeps Confirm disabled when nothing would change", async () => {
    stubApi({ skipped: ["c1", "c2", "c3"].map((uid) => ({ uid, reason: "unchanged" })) });
    renderDialog();

    await tick("mail");
    await waitFor(() => expect(preview()).toContain("0 checks will be updated."));
    expect(confirmButton().disabled).toBe(true);

    await tick("mail");
    expect(screen.queryByTestId("set-integrations-preview")).toBeNull();
  });

  it("stays open with a toast when the write fails", async () => {
    stubApi({ fail: true });
    const { onApplied } = renderDialog();

    await tick("mail");
    await waitFor(() => expect(confirmButton().disabled).toBe(false));
    fireEvent.click(confirmButton());

    await waitFor(() => expect(mocks.toast.error).toHaveBeenCalledWith("Could not update the integrations"));
    expect(onApplied).not.toHaveBeenCalled();
    expect(screen.getByTestId("set-integrations-dialog")).toBeTruthy();
  });

  it("offers to create one when there is none", async () => {
    stubApi({ integrations: [] });
    renderDialog();

    expect(await screen.findByTestId("notify-via-create-link")).toBeTruthy();
    expect(confirmButton().disabled).toBe(true);
  });
});

describe("bulkUpdateChecks over the server cap", () => {
  it("splits 1001 checks into two requests and merges the answers", async () => {
    const uids = Array.from({ length: 1001 }, (_, i) => `c${i}`);
    stubApi({ skipped: [{ uid: "c0", reason: "unchanged" }, { uid: "c1000", reason: "unchanged" }] });

    const result = await bulkUpdateChecks("acme", {
      checkUids: uids,
      changes: { integrations: { add: ["mail"] } },
      dryRun: true,
    });

    expect(patches().map((body) => body.checkUids.length)).toEqual([1000, 1]);
    expect(patches().every((body) => body.dryRun)).toBe(true);
    expect(result.data).toHaveLength(999);
    expect(result.skipped.map((s) => s.uid)).toEqual(["c0", "c1000"]);
    expect(result.dryRun).toBe(true);
  });
});
