/**
 * @vitest-environment jsdom
 *
 * Spec 2026-12-28-04: "Depends on…" of the selection bar. The hooks and the
 * picker are the real ones over a stubbed apiFetch, so the requests are
 * asserted as sent.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

const mocks = vi.hoisted(() => ({
  apiFetch: vi.fn(),
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}));

vi.mock("@/api/client", async () => ({
  ...(await vi.importActual<typeof import("@/api/client")>("@/api/client")),
  apiFetch: mocks.apiFetch,
}));
vi.mock("sonner", () => ({ toast: mocks.toast }));

import "@/i18n";
import { AddDependencyBulkDialog } from "./add-dependency-bulk";

interface PatchBody {
  checkUids: string[];
  changes: { dependsOn?: { parentCheckUid: string; kind: string; description?: string } };
  dryRun?: boolean;
}

type Skip = { uid: string; slug?: string; reason: string; code?: string };

const UIDS = ["c1", "c2", "c3", "c4", "c5", "c6"];

const patches = () =>
  mocks.apiFetch.mock.calls
    .filter(([, init]) => init?.method === "PATCH")
    .map(([, init]) => JSON.parse(init.body as string) as PatchBody);
const applied = () => patches().filter((body) => !body.dryRun);

function stubApi({
  skipped = [],
  appliedSkipped = skipped,
  fail,
}: { skipped?: Skip[]; appliedSkipped?: Skip[]; fail?: "preview" | "apply" } = {}) {
  mocks.apiFetch.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method === "PATCH") {
      const body = JSON.parse(init.body as string) as PatchBody;
      if (fail === (body.dryRun ? "preview" : "apply")) throw new Error("boom");
      const out = body.dryRun ? skipped : appliedSkipped;
      return {
        dryRun: !!body.dryRun,
        data: body.checkUids.filter((uid) => !out.some((skip) => skip.uid === uid)).map((uid) => ({ uid })),
        skipped: out,
      };
    }
    if (url.endsWith("/dependencies")) {
      return { data: { nodes: [{ uid: "c4", slug: "web", name: "Web front" }], edges: [] } };
    }
    return { data: [{ uid: "db", slug: "database", name: "Database" }] };
  });
}

function renderDialog() {
  const onApplied = vi.fn();
  const onOpenChange = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <AddDependencyBulkDialog
        org="acme"
        checkUids={UIDS}
        open
        onOpenChange={onOpenChange}
        onApplied={onApplied}
      />
    </QueryClientProvider>,
  );
  return { onApplied, onOpenChange };
}

const confirmButton = () => screen.getByTestId("add-dependency-confirm") as HTMLButtonElement;
const summary = () => screen.getByTestId("add-dependency-summary").textContent;
const pickParent = async () => {
  fireEvent.click(screen.getByTestId("add-dependency-parent"));
  fireEvent.click(await screen.findByTestId("check-picker-option-database"));
};

beforeEach(() => stubApi());
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("AddDependencyBulkDialog", () => {
  it("sends the parent, hard by default, with the description only when it applies", async () => {
    const { onApplied, onOpenChange } = renderDialog();
    expect(confirmButton().disabled).toBe(true);
    expect(patches()).toEqual([]);
    expect(screen.queryByTestId("add-dependency-preview")).toBeNull();

    await pickParent();
    await waitFor(() => expect(confirmButton().disabled).toBe(false));
    expect(summary()).toBe("6 checks will depend on Database.");
    expect(screen.queryByTestId("add-dependency-loops")).toBeNull();

    fireEvent.change(screen.getByTestId("add-dependency-description"), { target: { value: " needs the db " } });
    expect(confirmButton().disabled).toBe(false);
    fireEvent.click(confirmButton());
    await waitFor(() => expect(onApplied).toHaveBeenCalled());

    // The success refreshes the preview: only the first two requests matter.
    expect(patches().slice(0, 2)).toEqual([
      { checkUids: UIDS, changes: { dependsOn: { parentCheckUid: "db", kind: "hard" } }, dryRun: true },
      {
        checkUids: UIDS,
        changes: { dependsOn: { parentCheckUid: "db", kind: "hard", description: "needs the db" } },
      },
    ]);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(mocks.toast.success).toHaveBeenCalledWith("Dependency added to 6 checks");
    expect(mocks.toast.warning).not.toHaveBeenCalled();
  });

  it("says why each check is left alone and names the loops", async () => {
    stubApi({
      skipped: [
        { uid: "c1", reason: "unchanged" },
        { uid: "c2", reason: "unchanged" },
        { uid: "c3", reason: "rejected", code: "DEPENDENCY_SELF" },
        { uid: "c4", slug: "web", reason: "rejected", code: "DEPENDENCY_CYCLE" },
        { uid: "c5", reason: "read_only" },
      ],
    });
    const { onApplied } = renderDialog();

    await pickParent();
    await waitFor(() => expect(confirmButton().disabled).toBe(false));
    expect(summary()).toBe(
      "1 check will depend on Database. 2 already do. 1 is the parent itself. 1 would create a loop. " +
        "1 check will be left untouched.",
    );
    await waitFor(() => expect(screen.getByTestId("add-dependency-loops").textContent).toBe("Web front"));

    fireEvent.click(confirmButton());
    await waitFor(() => expect(onApplied).toHaveBeenCalled());
    expect(applied()[0].changes).toEqual({ dependsOn: { parentCheckUid: "db", kind: "hard" } });
    // Neither the parent nor the checks already there are worth a warning.
    expect(mocks.toast.warning).toHaveBeenCalledWith("2 checks were left untouched");
  });

  it("keeps Confirm disabled when nothing would change", async () => {
    stubApi({
      skipped: UIDS.map((uid, i) =>
        i === 0 ? { uid, slug: "api", reason: "rejected", code: "DEPENDENCY_CYCLE" } : { uid, reason: "unchanged" },
      ),
    });
    renderDialog();

    await pickParent();
    await waitFor(() => expect(summary()).toBe("0 checks will depend on Database. 5 already do. 1 would create a loop."));
    // Not in the graph: its slug.
    expect(screen.getByTestId("add-dependency-loops").textContent).toBe("api");
    expect(confirmButton().disabled).toBe(true);
  });

  it.each([
    ["the request fails", { fail: "apply" as const }],
    ["no check could be written", { appliedSkipped: UIDS.map((uid) => ({ uid, reason: "error" })) }],
  ])("stays open with a toast when %s", async (_name, api) => {
    stubApi(api);
    const { onApplied } = renderDialog();

    await pickParent();
    await waitFor(() => expect(confirmButton().disabled).toBe(false));
    fireEvent.click(confirmButton());

    await waitFor(() => expect(mocks.toast.error).toHaveBeenCalledWith("Could not add the dependency"));
    expect(mocks.toast.success).not.toHaveBeenCalled();
    expect(onApplied).not.toHaveBeenCalled();
    expect(screen.getByTestId("add-dependency-dialog")).toBeTruthy();
  });

  it("says so when the preview fails, and forgets the choice on close", async () => {
    stubApi({ fail: "preview" });
    const { onOpenChange } = renderDialog();

    await pickParent();
    await waitFor(() =>
      expect(screen.getByTestId("add-dependency-preview").textContent).toBe("Could not preview the change"),
    );
    expect(confirmButton().disabled).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(screen.queryByTestId("add-dependency-preview")).toBeNull();
  });
});
