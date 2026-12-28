/**
 * @vitest-environment jsdom
 *
 * The unsaved-changes hook must drive TanStack Router's `useBlocker` with the
 * resolver variant (`withResolver: true`) so the caller can inspect
 * `blocker.status` and call `proceed()`/`reset()`, must forward the caller's
 * dirty flag to `shouldBlockFn`, must not register (or add any manual
 * `beforeunload` listener) while pristine, and must return the blocker the
 * router produced.
 */
import { describe, expect, it, vi, beforeEach } from "vitest";
import { renderHook } from "@testing-library/react";
import { useBlocker } from "@tanstack/react-router";
import { useUnsavedChanges } from "./use-unsaved-changes";

vi.mock("@tanstack/react-router", () => ({
  useBlocker: vi.fn(() => ({
    status: "idle",
    current: undefined,
    next: undefined,
    action: undefined,
    proceed: undefined,
    reset: undefined,
  })),
}));

type Location = { pathname: string; search: Record<string, unknown> };
type BlockerOpts = {
  shouldBlockFn: (args: { current: Location; next: Location }) => boolean;
  enableBeforeUnload?: boolean;
  withResolver?: boolean;
  disabled?: boolean;
};

const newCheck: Location = { pathname: "/orgs/acme/checks/new", search: {} };
const checkList: Location = { pathname: "/orgs/acme/checks", search: {} };

function latestOpts(): BlockerOpts {
  return vi.mocked(useBlocker).mock.calls.at(-1)![0] as unknown as BlockerOpts;
}

const idleBlocker = {
  status: "idle" as const,
  current: undefined,
  next: undefined,
  action: undefined,
  proceed: undefined,
  reset: undefined,
};

beforeEach(() => {
  vi.mocked(useBlocker).mockClear();
  vi.mocked(useBlocker).mockImplementation(() => idleBlocker);
});

describe("useUnsavedChanges", () => {
  it("passes the resolver variant to useBlocker and forwards the dirty flag", () => {
    const { rerender } = renderHook(
      ({ dirty }) => useUnsavedChanges(dirty),
      { initialProps: { dirty: true } },
    );

    expect(useBlocker).toHaveBeenCalledTimes(1);
    const opts = latestOpts();
    expect(opts.withResolver).toBe(true);
    expect(opts.disabled).toBe(false);
    expect(opts.shouldBlockFn({ current: newCheck, next: checkList })).toBe(true);

    rerender({ dirty: false });
    const latest = latestOpts();
    expect(latest.disabled).toBe(true);
    expect(
      latest.shouldBlockFn({ current: newCheck, next: checkList }),
    ).toBe(false);
  });

  it("lets a search-only change on the same page through", () => {
    renderHook(() => useUnsavedChanges(true, ["template"]));

    const { shouldBlockFn, enableBeforeUnload } = latestOpts();
    expect(
      shouldBlockFn({
        current: { ...newCheck, search: { checkType: "http", label: "a:b" } },
        next: { ...newCheck, search: { checkType: "tcp", label: ["a:b"] } },
      }),
    ).toBe(false);
    // Reload and tab close stay on the router's default, which is to prompt.
    expect(enableBeforeUnload).toBeUndefined();
  });

  it("blocks the same route with another org, whatever the search", () => {
    renderHook(() => useUnsavedChanges(true));

    const next = { ...newCheck, pathname: "/orgs/acme-2/checks/new" };
    expect(latestOpts().shouldBlockFn({ current: newCheck, next })).toBe(true);
  });

  it("blocks a search change that replaces the form", () => {
    renderHook(() => useUnsavedChanges(true, ["template"]));

    const { shouldBlockFn } = latestOpts();
    const fromTemplate = { ...newCheck, search: { template: "acme/web" } };
    expect(shouldBlockFn({ current: newCheck, next: fromTemplate })).toBe(true);
    expect(shouldBlockFn({ current: fromTemplate, next: newCheck })).toBe(true);
  });

  it("returns the blocker produced by the router", () => {
    const blocked = {
      status: "blocked" as const,
      current: undefined,
      next: undefined,
      action: undefined,
      proceed: vi.fn(),
      reset: vi.fn(),
    };
    vi.mocked(useBlocker).mockImplementation(() => blocked);

    const { result } = renderHook(() => useUnsavedChanges(true));
    expect(result.current.blocker).toBe(blocked);
    expect(result.current.blocker.status).toBe("blocked");
  });

  it("never registers a manual beforeunload listener", () => {
    const addSpy = vi.spyOn(window, "addEventListener");
    renderHook(({ dirty }) => useUnsavedChanges(dirty), {
      initialProps: { dirty: false },
    });
    renderHook(() => useUnsavedChanges(true));

    const beforeUnloadAdds = addSpy.mock.calls.filter(
      ([type]) => type === "beforeunload",
    );
    expect(beforeUnloadAdds).toHaveLength(0);
    addSpy.mockRestore();
  });
});
