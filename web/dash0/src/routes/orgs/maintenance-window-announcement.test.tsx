/**
 * @vitest-environment jsdom
 *
 * A maintenance announcement goes to the subscribers that follow what the
 * window covers (spec 2027-01-01-07), so both forms set the checks before the
 * request that announces.
 */
import type { ComponentType } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render } from "@testing-library/react";
import "@/i18n";

const { calls, form, formMock } = vi.hoisted(() => {
  const captured: { submit?: (values: object) => Promise<void> } = {};
  return {
    calls: [] as unknown[][],
    form: captured,
    formMock: (props: { onSubmit: (values: object) => Promise<void> }) => {
      captured.submit = props.onSubmit;
      return null;
    },
  };
});

vi.mock("@tanstack/react-router", () => ({
  createFileRoute: () => (options: Record<string, unknown>) => ({
    options,
    useParams: () => ({ org: "acme", maintenanceWindowUid: "w1" }),
  }),
  useNavigate: () => () => {},
}));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useQueryClient: () => ({ invalidateQueries: () => {} }),
}));
vi.mock("@/api/client", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  apiFetch: async (path: string, init: { method: string; body: string }) => {
    calls.push([init.method, path.split("/").pop(), JSON.parse(init.body)]);
  },
}));
vi.mock("@/api/hooks", () => {
  const mutation = (name: string) => () => ({
    isPending: false,
    mutateAsync: async (body: unknown) => {
      calls.push([name, body]);
      return { uid: "w1" };
    },
  });
  return {
    useCreateMaintenanceWindow: mutation("create"),
    useUpdateMaintenanceWindow: mutation("update"),
    useSetMaintenanceWindowChecks: mutation("checks"),
    useMaintenanceWindow: () => ({ data: { uid: "w1" } }),
    useMaintenanceWindowChecks: () => ({ data: [] }),
  };
});
vi.mock("@/components/shared/maintenance-window-form", () => ({
  MaintenanceWindowForm: formMock,
}));

const routes = import.meta.glob<{
  Route: { options: { component: ComponentType } };
}>("./$org/maintenance-windows.*.tsx");

async function submit(path: string, values: object) {
  const { Route } = await routes[path]();
  const Page = Route.options.component;
  render(<Page />);
  await act(async () => form.submit?.(values));
}

const NEW = "./$org/maintenance-windows.new.tsx";
const checks = { checkUids: ["c1"], checkGroupUids: [] };
const noChecks = { checkUids: [], checkGroupUids: [] };

afterEach(() => {
  cleanup();
  calls.length = 0;
});

describe("a maintenance window is announced once its checks are set", () => {
  it("on create", async () => {
    await submit(NEW, {
      window: { title: "DB", notifySubscribers: true },
      ...checks,
    });
    expect(calls).toEqual([
      ["create", { title: "DB", notifySubscribers: false }],
      ["PUT", "checks", checks],
      ["PATCH", "w1", { notifySubscribers: true }],
    ]);
  });

  it("on create, in one request without checks or without an announcement", async () => {
    await submit(NEW, {
      window: { title: "DB", notifySubscribers: true },
      ...noChecks,
    });
    await submit(NEW, { window: { title: "DB" }, ...checks });
    expect(calls).toEqual([
      ["create", { title: "DB", notifySubscribers: true }],
      ["create", { title: "DB" }],
      ["PUT", "checks", checks],
    ]);
  });

  it("on edit", async () => {
    await submit("./$org/maintenance-windows.$maintenanceWindowUid.edit.tsx", {
      window: { notifySubscribers: true },
      ...checks,
    });
    expect(calls).toEqual([
      ["checks", checks],
      ["update", { notifySubscribers: true }],
    ]);
  });
});
