import { describe, expect, it } from "vitest";

import { pterodactylModule } from "./game";

// Spec 2026-12-27-01: all the servers of the panel, with an administrator's key.
describe("pterodactylModule — allServers", () => {
  const panel = { url: "https://panel.acme.com", apiKey: "ptlc_x" };

  it("round-trips the switch", () => {
    const state = pterodactylModule.fromConfig({ ...panel, allServers: true });
    expect(state.allServers).toBe(true);
    expect(pterodactylModule.toConfig(state)).toEqual({ config: { ...panel, allServers: true }, errors: [] });
  });

  it("writes nothing when off", () => {
    const state = pterodactylModule.fromConfig(panel);
    expect(state.allServers).toBe(false);
    expect(pterodactylModule.toConfig(state).config).toEqual(panel);
  });

  it("drops it from a check on one server: the server refuses the two together", () => {
    const state = pterodactylModule.fromConfig({ ...panel, allServers: true });
    expect(pterodactylModule.toConfig({ ...state, server: "1a2b3c4d" }).config).toEqual({
      ...panel,
      server: "1a2b3c4d",
    });
  });
});
