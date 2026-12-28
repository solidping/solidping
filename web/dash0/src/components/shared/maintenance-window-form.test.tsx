/**
 * @vitest-environment jsdom
 *
 * One-time maintenance-window form behavior for issue #1877: zone-aware
 * defaults (Start = now↑5min, End = Start + 30 min), End follows Start until
 * edited by hand, and the open-ended checkbox clears/disables End and encodes
 * `endAt: null`.
 */
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import "@/i18n";
import type {
  CreateMaintenanceWindowRequest,
  MaintenanceWindow,
} from "@/api/hooks";
import {
  defaultEndInput,
  defaultStartInput,
  utcToZonedInput,
  zonedInputToUtc,
} from "@/lib/maintenance-window-timezone";
import { MaintenanceWindowForm } from "./maintenance-window-form";

vi.mock("@tanstack/react-router", () => ({
  useParams: () => ({ org: "acmetech" }),
}));

// The unsaved-changes guard needs a router context; stub it — the guard itself
// is covered elsewhere.
vi.mock("@/hooks/use-unsaved-changes", () => ({
  useUnsavedChanges: () => ({
    blocker: { status: "idle", reset: () => {}, proceed: () => {} },
  }),
}));

// The form fetches status pages for the publish card; stub the hook out —
// publication is not what's under test here.
vi.mock("@/api/hooks", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/hooks")>();
  return {
    ...actual,
    useStatusPages: () => ({ data: [] }),
  };
});

afterEach(cleanup);

// jsdom lacks ResizeObserver; the Radix popover/checkbox internals use it.
// jsdom lacks scrollIntoView; cmdk scrolls the selected combobox item on mount.
Element.prototype.scrollIntoView ??= () => {};

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {};
};

function renderForm(
  props: Partial<Parameters<typeof MaintenanceWindowForm>[0]> = {},
) {
  const qc = new QueryClient();
  const onSubmit = vi.fn().mockResolvedValue(undefined);
  const tree: ReactElement = (
    <QueryClientProvider client={qc}>
      <MaintenanceWindowForm
        mode="create"
        isPending={false}
        onSubmit={onSubmit}
        onCancel={() => {}}
        {...props}
      />
    </QueryClientProvider>
  );
  render(tree);
  return { onSubmit };
}

function setInputs(
  title: string,
  start: string,
  end: string,
) {
  fireEvent.change(screen.getByTestId("mw-title-input"), {
    target: { value: title },
  });
  fireEvent.change(screen.getByTestId("mw-start-input"), {
    target: { value: start },
  });
  fireEvent.change(screen.getByTestId("mw-end-input"), {
    target: { value: end },
  });
}

async function submit() {
  fireEvent.click(screen.getByTestId("mw-submit-button"));
}

const TZ = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

describe("MaintenanceWindowForm — one-time defaults", () => {
  it("prefills Start = now↑5min and End = Start + 30 min", () => {
    renderForm();
    const start = (screen.getByTestId("mw-start-input") as HTMLInputElement).value;
    const end = (screen.getByTestId("mw-end-input") as HTMLInputElement).value;
    expect(start).toBe(defaultStartInput(TZ));
    expect(end).toBe(defaultEndInput(defaultStartInput(TZ)));
  });

  it("End follows Start (+30 min) while untouched", () => {
    renderForm();
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-01T09:00" },
    });
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(
      "2026-03-01T09:30",
    );
  });

  it("stops following once End has been edited by hand", () => {
    renderForm();
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-01T09:00" },
    });
    fireEvent.change(screen.getByTestId("mw-end-input"), {
      target: { value: "2026-03-01T11:00" },
    });
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-01T10:00" },
    });
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(
      "2026-03-01T11:00",
    );
  });
});

describe("MaintenanceWindowForm — open-ended", () => {
  it("clears and disables End when ticked; restores Start+30 on untick", () => {
    renderForm();
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-01T09:00" },
    });
    const checkbox = screen.getByTestId("mw-open-ended");
    fireEvent.click(checkbox);
    const end = screen.getByTestId("mw-end-input") as HTMLInputElement;
    expect(end.value).toBe("");
    expect(end.disabled).toBe(true);
    fireEvent.click(checkbox);
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(
      "2026-03-01T09:30",
    );
  });

  it("encodes endAt: null when open-ended", async () => {
    const { onSubmit } = renderForm();
    setInputs("DB work", "2026-03-01T09:00", "");
    fireEvent.click(screen.getByTestId("mw-open-ended"));
    await submit();
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const payload = onSubmit.mock.calls[0][0] as {
      window: CreateMaintenanceWindowRequest;
    };
    expect(payload.window.endAt).toBeNull();
    expect(payload.window.recurrence).toBe("none");
    // The zone wall clock 09:00 must round-trip to the same instant the pure
    // helper computes for the runner's zone.
    expect(payload.window.startAt).toBe(
      zonedInputToUtc("2026-03-01", "09:00", TZ),
    );
  });

  it("skips End validation when open-ended (End left empty)", async () => {
    const { onSubmit } = renderForm();
    // Deliberately never touch End beyond the checkbox path.
    setInputs("DB work", "2026-03-01T09:00", "2026-03-01T09:30");
    fireEvent.click(screen.getByTestId("mw-open-ended"));
    await submit();
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(
      (onSubmit.mock.calls[0][0] as { window: CreateMaintenanceWindowRequest })
        .window.endAt,
    ).toBeNull();
  });

  it("still validates End after Start for a bounded window", async () => {
    const { onSubmit } = renderForm();
    setInputs("DB work", "2026-03-01T09:00", "2026-03-01T08:00");
    await submit();
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId("mw-end-input").getAttribute("aria-invalid")).toBe(
      "true",
    );
  });

  it("encodes a bounded window's zone wall clock as UTC instants", async () => {
    const { onSubmit } = renderForm();
    // jsdom runs in the test runner's zone; only assert against UTC when the
    // zone is UTC, otherwise assert the end/start delta of 30 minutes.
    setInputs("DB work", "2026-03-01T09:00", "2026-03-01T09:30");
    await submit();
    const payload = onSubmit.mock.calls[0][0] as {
      window: CreateMaintenanceWindowRequest;
    };
    const start = new Date(payload.window.startAt).getTime();
    const end = new Date(payload.window.endAt as string).getTime();
    expect(end - start).toBe(30 * 60 * 1000);
    if (TZ === "UTC") {
      expect(payload.window.startAt).toBe("2026-03-01T09:00:00.000Z");
    }
  });
});

describe("MaintenanceWindowForm — edit mode keeps the stored End", () => {
  const storedWindow: MaintenanceWindow = {
    uid: "mw-7",
    title: "DB work",
    startAt: "2026-03-01T08:00:00Z",
    endAt: "2026-03-01T10:00:00Z",
    recurrence: "none",
    createdAt: "2026-02-01T00:00:00Z",
    updatedAt: "2026-02-01T00:00:00Z",
  };

  it("does not rewrite the persisted End when Start changes", () => {
    renderForm({ mode: "edit", initialData: storedWindow });
    const endBefore = (screen.getByTestId("mw-end-input") as HTMLInputElement).value;
    expect(endBefore).not.toBe("");
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-02T09:00" },
    });
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(endBefore);
  });

  it("still keeps the create default where End follows Start (+30 min)", () => {
    renderForm({ mode: "create" });
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-01T09:00" },
    });
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(
      "2026-03-01T09:30",
    );
  });
});

describe("MaintenanceWindowForm — timezone switch preserves instants", () => {
  // The runner's zone is the default picker value; skip when it collides with
  // the zones the scenario picks. Node's Intl zone list has no bare "UTC", so
  // patch it in for the picker before rendering.
  const run = TZ !== "Europe/Paris" && TZ !== "UTC";
  it.skipIf(!run)("converts Start/End wall clocks when switching Europe/Paris ↔ UTC", async () => {
    const realZones: string[] = Intl.supportedValuesOf("timeZone");
    const spy = vi
      .spyOn(Intl, "supportedValuesOf")
      .mockReturnValue([...realZones, "UTC"]);
    renderForm();
    fireEvent.change(screen.getByTestId("mw-start-input"), {
      target: { value: "2026-03-01T09:00" },
    });
    fireEvent.change(screen.getByTestId("mw-end-input"), {
      target: { value: "2026-03-01T09:30" },
    });

    const pick = async (tz: string) => {
      fireEvent.click(screen.getByTestId("mw-timezone-select"));
      await screen.findByRole("listbox");
      const item = screen
        .getAllByRole("option")
        .find((el) => el.textContent === tz);
      expect(item).toBeDefined();
      fireEvent.click(item!);
    };

    // The same instants re-render in Europe/Paris (CET, UTC+1 on 2026-03-01):
    // shifted by the old zone's offset, and the UTC cross-check line shows the
    // unchanged instants.
    const startIso = zonedInputToUtc("2026-03-01", "09:00", TZ)!;
    const endIso = zonedInputToUtc("2026-03-01", "09:30", TZ)!;
    const parisStart = utcToZonedInput(startIso, "Europe/Paris")!;
    const parisEnd = utcToZonedInput(endIso, "Europe/Paris")!;
    await pick("Europe/Paris");
    expect((screen.getByTestId("mw-start-input") as HTMLInputElement).value).toBe(
      `${parisStart.date}T${parisStart.time}`,
    );
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(
      `${parisEnd.date}T${parisEnd.time}`,
    );
    expect(screen.getByTestId("mw-start-utc").textContent).toContain(
      utcToZonedInput(startIso, "UTC")!.time,
    );
    expect(screen.getByTestId("mw-end-utc").textContent).toContain(
      utcToZonedInput(endIso, "UTC")!.time,
    );

    // Switching to UTC shows the same preserved instants as UTC wall clocks
    // (the typed digits were in the runner's zone, so UTC reads them shifted).
    const utcStart = utcToZonedInput(startIso, "UTC")!;
    const utcEnd = utcToZonedInput(endIso, "UTC")!;
    await pick("UTC");
    expect((screen.getByTestId("mw-start-input") as HTMLInputElement).value).toBe(
      `${utcStart.date}T${utcStart.time}`,
    );
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).value).toBe(
      `${utcEnd.date}T${utcEnd.time}`,
    );
    expect(screen.getByTestId("mw-start-utc").textContent).toContain(
      utcStart.time,
    );
    spy.mockRestore();
  });
});

describe("MaintenanceWindowForm — edit prefill of an open-ended window", () => {
  it("ticks the checkbox and renders the stored start in the browser zone", () => {
    const stored: MaintenanceWindow = {
      uid: "mw-9",
      title: "DB work",
      startAt: "2026-03-01T08:00:00Z",
      endAt: null,
      recurrence: "none",
      createdAt: "2026-02-01T00:00:00Z",
      updatedAt: "2026-02-01T00:00:00Z",
    };
    renderForm({ mode: "edit", initialData: stored });
    expect(
      screen.getByTestId("mw-open-ended").getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      screen.getByTestId("mw-open-ended").getAttribute("data-state"),
    ).toBe("checked");
    expect((screen.getByTestId("mw-end-input") as HTMLInputElement).disabled).toBe(
      true,
    );
    // Start must render as the zone wall clock of 08:00Z (not raw UTC unless
    // the zone is UTC).
    const start = (screen.getByTestId("mw-start-input") as HTMLInputElement).value;
    const utcDate = new Date("2026-03-01T08:00:00Z");
    if (TZ === "UTC") {
      expect(start).toBe("2026-03-01T08:00");
    } else {
      const fmt = new Intl.DateTimeFormat("en-CA", {
        timeZone: TZ,
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      });
      const parts = Object.fromEntries(
        fmt.formatToParts(utcDate).map((p) => [p.type, p.value]),
      );
      expect(start).toBe(
        `${parts.year}-${parts.month}-${parts.day}T${parts.hour === "24" ? "00" : parts.hour}:${parts.minute}`,
      );
    }
  });
});
