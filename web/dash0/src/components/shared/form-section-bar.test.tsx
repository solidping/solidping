/**
 * @vitest-environment jsdom
 *
 * The list of unsaved changes prints typed values as page text, which the
 * session replay keeps: they must sit under `ph-no-capture` (spec
 * 2026-12-28-02).
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@/i18n";
import type { FormChange } from "@/lib/form-changes";
import { FormSectionBar } from "./form-section-bar";

// jsdom has no ResizeObserver; the bar measures its own height with it.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

afterEach(cleanup);

function openList(changes: FormChange[]) {
  render(
    <form>
      <FormSectionBar
        sections={[{ id: "basics", label: "Basics" }]}
        changes={changes}
        problemCount={0}
        onShowProblems={vi.fn()}
        onCancel={vi.fn()}
        isPending={false}
        submitLabel="Save"
        pendingLabel="Saving"
        testIdPrefix="check"
      />
      <div id="basics" />
    </form>,
  );
  fireEvent.click(screen.getByTestId("form-changes-button"));
  return within(screen.getByTestId("form-changes-list"));
}

const isBlocked = (element: Element) => element.closest(".ph-no-capture") !== null;

describe("FormSectionBar list of unsaved changes", () => {
  it("keeps the old and the new value of any field out of the replay", () => {
    const list = openList([
      { key: "config.delivery_to", label: "Delivery address", before: "old@inbox.acme.com", after: "new@inbox.acme.com" },
      { key: "name", label: "Name", before: "Old name", after: "New name" },
    ]);

    for (const text of ["old@inbox.acme.com", /new@inbox\.acme\.com/, "Old name", /New name/]) {
      // getByText also proves that the user still reads the value.
      expect(isBlocked(list.getByText(text))).toBe(true);
    }
  });

  it("leaves the labels and the edited mark readable in the replay", () => {
    const list = openList([
      { key: "config.url", label: "URL", before: "https://acme.com", after: "https://acme.com/ready" },
      { key: "config.password", label: "Password", before: null, after: null },
    ]);

    for (const text of ["URL", "Password", "Edited"]) {
      expect(isBlocked(list.getByText(text))).toBe(false);
    }
  });
});
