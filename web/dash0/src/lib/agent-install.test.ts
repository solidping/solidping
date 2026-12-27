import { describe, expect, it } from "vitest";
import { linuxInstallCommand } from "./agent-install";

describe("linuxInstallCommand", () => {
  it("fills in the server and the token", () => {
    expect(linuxInstallCommand("https://ping.acme.com", "spe_abc")).toBe(
      [
        "curl -fsSL https://solidping.io/install.sh | sh -s -- \\",
        "  --agent-server https://ping.acme.com \\",
        "  --agent-token spe_abc",
      ].join("\n"),
    );
  });

  it("accepts cleartext only for an http server that is not loopback", () => {
    expect(linuxInstallCommand("http://192.0.2.10:4000", "spe_abc")).toContain("--agent-allow-insecure");
    for (const origin of ["http://localhost:4000", "http://127.0.0.1:4000", "http://[::1]:4000", "https://ping.acme.com"]) {
      expect(linuxInstallCommand(origin, "spe_abc")).not.toContain("--agent-allow-insecure");
    }
  });
});
