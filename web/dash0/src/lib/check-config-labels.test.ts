import { describe, expect, it } from "vitest";
import checks from "@/locales/en/checks.json";
import { checkTypeRegistry } from "@/components/checks/form/types";
import { configKeyLabel, configLabelKeys, withoutHint } from "./check-config-labels";

const translation = (path: string): unknown =>
  path.split(".").reduce<unknown>((node, part) => (node as Record<string, unknown> | undefined)?.[part], checks);

describe("check config labels", () => {
  for (const [type, module] of Object.entries(checkTypeRegistry)) {
    it(`labels every config key of ${type}`, () => {
      const missing = module.ownedKeys.filter((key) => {
        const keys = configLabelKeys(type, key);
        return !keys || keys.some((k) => typeof translation(k) !== "string");
      });
      expect(missing).toEqual([]);
    });
  }

  it("falls back to a readable key", () => {
    expect(configKeyLabel("acme-plugin", "retryBudget_ms", ((k: string) => k) as never)).toBe("Retry budget ms");
  });

  it("drops the trailing hint of a label", () => {
    expect(withoutHint("Timeout (optional)")).toBe("Timeout");
    expect(withoutHint("タイムアウト（任意）")).toBe("タイムアウト");
    expect(withoutHint("Slug")).toBe("Slug");
  });
});
