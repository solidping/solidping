/**
 * @vitest-environment jsdom
 */
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Check, PrivateLocationMonitor, RegionDefinition } from "@/api/hooks";
import { useRelayLocation } from "./use-relay-location";

type EnableOptions = { onSuccess: (monitor: PrivateLocationMonitor) => void; onError: () => void };

const mocks = vi.hoisted(() => ({
  enable: vi.fn<(slug: string, options: EnableOptions) => void>(),
  success: vi.fn(),
  error: vi.fn(),
}));

vi.mock("@/api/hooks", () => ({
  useEnableLivenessMonitor: () => ({ mutate: mocks.enable, isPending: false }),
}));
vi.mock("sonner", () => ({ toast: { success: mocks.success, error: mocks.error } }));

const relays = { relay: "yes", "check-type-postgresql": "no" };
const HOME: RegionDefinition = { slug: "@home", emoji: "🏠", name: "Home", private: true, capabilities: relays };
const OFFICE: RegionDefinition = { slug: "@office", emoji: "", name: "Office", private: true, capabilities: { relay: "no" } };

const monitor = (uid: string, region: string, enabled = true) =>
  ({ uid, type: "private-location", enabled, config: { region } }) as unknown as Check;
const bastion = { uid: "ssh-1", type: "ssh", enabled: true, config: {} } as unknown as Check;

function setup(options: Partial<Parameters<typeof useRelayLocation>[0]> = {}) {
  const onTunnelChange = vi.fn();
  const onPicked = vi.fn();
  const { result } = renderHook(() =>
    useRelayLocation({
      org: "acme",
      type: "postgresql",
      supportsTunnel: true,
      regions: [HOME, OFFICE],
      tunnelChecks: [bastion, monitor("home-1", "@home"), monitor("office-1", "@office")],
      tunnelCheckUid: "",
      onTunnelChange,
      onPicked,
      ...options,
    }),
  );
  return { relay: result.current, onTunnelChange, onPicked };
}

describe("useRelayLocation", () => {
  beforeEach(() => vi.clearAllMocks());

  it("goes through the monitor of the picked location", () => {
    const { relay, onTunnelChange, onPicked } = setup();
    relay.pick("@home");
    expect(onTunnelChange).toHaveBeenCalledWith("home-1");
    expect(onPicked).toHaveBeenCalled();
    expect(mocks.enable).not.toHaveBeenCalled();
  });

  it.each([
    ["disabled", [monitor("home-1", "@home", false)]],
    ["missing", []],
  ])("turns a %s monitor back on first", (_, tunnelChecks) => {
    const { relay, onTunnelChange, onPicked } = setup({ tunnelChecks });
    relay.pick("@home");
    expect(mocks.enable.mock.calls[0][0]).toBe("home");
    expect(onTunnelChange).not.toHaveBeenCalled();

    act(() => mocks.enable.mock.calls[0][1].onSuccess({ uid: "home-2", slug: "home", enabled: true, status: "up" }));
    expect(onTunnelChange).toHaveBeenCalledWith("home-2");
    expect(onPicked).toHaveBeenCalled();
    expect(mocks.success).toHaveBeenCalled();
  });

  it("changes nothing when the monitor cannot be turned on", () => {
    const { relay, onTunnelChange, onPicked } = setup({ tunnelChecks: [] });
    relay.pick("@home");
    act(() => mocks.enable.mock.calls[0][1].onError());
    expect(mocks.error).toHaveBeenCalled();
    expect(onTunnelChange).not.toHaveBeenCalled();
    expect(onPicked).not.toHaveBeenCalled();
  });

  it("names the location the check goes through", () => {
    expect(setup({ tunnelCheckUid: "home-1" }).relay.chosen).toBe("@home");
    expect(setup({ tunnelCheckUid: "ssh-1" }).relay.chosen).toBeUndefined();
    expect(setup({ tunnelCheckUid: "home-1", supportsTunnel: false }).relay.chosen).toBeUndefined();
  });

  it("offers the locations that relay, and keeps the current one", () => {
    const offered = (relay: ReturnType<typeof setup>["relay"]) =>
      [bastion, monitor("home-1", "@home"), monitor("office-1", "@office")]
        .filter(relay.isOffered)
        .map((check) => check.uid);
    expect(offered(setup().relay)).toEqual(["ssh-1", "home-1"]);
    expect(offered(setup({ tunnelCheckUid: "office-1" }).relay)).toEqual(["ssh-1", "home-1", "office-1"]);
  });

  it("is the only way for a type the agents do not run and a type that can tunnel", () => {
    expect(setup().relay.isOnlyWay(HOME)).toBe(true);
    expect(setup({ type: "http" }).relay.isOnlyWay(HOME)).toBe(false);
    expect(setup({ supportsTunnel: false }).relay.isOnlyWay(HOME)).toBe(false);
  });

  it("is possible in a location that relays, even when one of its agents runs the type", () => {
    const mixed = { ...HOME, capabilities: { relay: "yes", "check-type-postgresql": "yes" } } as RegionDefinition;
    expect(setup().relay.isOnlyWay(mixed)).toBe(false);
    expect(setup().relay.isPossible(mixed)).toBe(true);
    expect(setup({ supportsTunnel: false }).relay.isPossible(mixed)).toBe(false);
    expect(setup().relay.isPossible(OFFICE)).toBe(false);
    expect(setup().relay.isPossible(undefined)).toBe(false);
  });
});
