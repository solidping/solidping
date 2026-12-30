/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import i18next from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

import { MoveCheckDescription } from "./move-check-description";

const bundles = import.meta.glob<Record<string, unknown>>("../../locales/*/checks.json", {
  eager: true,
  import: "default",
});
const locales = Object.entries(bundles).map(([path, bundle]) => ({
  lng: path.split("/").at(-2) ?? "",
  bundle,
}));

afterEach(cleanup);

function renderDescription(lng: string, bundle: Record<string, unknown>, name: string) {
  const instance = i18next.createInstance();
  void instance.use(initReactI18next).init({
    lng,
    defaultNS: "checks",
    resources: { [lng]: { checks: bundle } },
    interpolation: { escapeValue: false },
    react: { useSuspense: false },
  });

  return render(
    <I18nextProvider i18n={instance}>
      <MoveCheckDescription name={name} />
    </I18nextProvider>,
  ).container;
}

describe("MoveCheckDescription", () => {
  it("covers every locale", () => {
    expect(locales.length).toBeGreaterThan(1);
  });

  it.each(locales)("puts the check name in bold in $lng", ({ lng, bundle }) => {
    const container = renderDescription(lng, bundle, "Acme API");

    const name = screen.getByTestId("change-group-check-name");
    expect(name.tagName).toBe("STRONG");
    expect(name.textContent).toBe("Acme API");
    expect(container.textContent).not.toContain("<");
    expect(container.textContent).not.toContain("dialog.");
  });

  it.each(["<b>API</b>", "a </strong> b", "R&D / it's \"up\"", "&lt;api&gt;"])(
    "shows the name %s as typed",
    (name) => {
      const en = locales.find((locale) => locale.lng === "en");
      const container = renderDescription("en", en?.bundle ?? {}, name);

      expect(screen.getByTestId("change-group-check-name").textContent).toBe(name);
      expect(container.textContent).toBe(`Move ${name} to a different group.`);
    },
  );
});
