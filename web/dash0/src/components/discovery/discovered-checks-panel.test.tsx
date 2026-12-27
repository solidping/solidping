/**
 * @vitest-environment jsdom
 *
 * Clearing a list of suggestions takes one confirmation for the whole
 * selection, not one per suggestion.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@/i18n";
import type { DiscoveredCheck } from "@/api/hooks";

const { dismissChecks, idle } = vi.hoisted(() => ({
  dismissChecks: vi.fn(),
  idle: () => ({ mutate: vi.fn(), isPending: false }),
}));

vi.mock("@/api/hooks", () => ({
  useDismissCheck: idle,
  useDismissChecks: () => ({ mutate: dismissChecks, isPending: false }),
  useDismissGroup: idle,
  usePromoteChecks: idle,
  useRestoreDiscoveredCheck: idle,
}));

import { DiscoveredChecksPanel } from "./discovered-checks-panel";

function row(n: number, extra: Partial<DiscoveredCheck> = {}): DiscoveredCheck {
  return {
    uid: `uid-${n}`,
    name: `acme-${n}`,
    type: "docker",
    source: "docker",
    groupKey: `group-${n}`,
    groupLabel: `acme-${n}`,
    state: "new",
    config: {},
    ...extra,
  } as DiscoveredCheck;
}

const ROWS = [row(1), row(2), row(3), row(4, { state: "promoted", promotedToCheckUid: "check-4" })];

function renderPanel(rows = ROWS) {
  return render(
    <DiscoveredChecksPanel
      org="acme"
      rows={rows}
      isLoading={false}
      onChanged={() => {}}
      emptyTitle="Empty"
      emptyDescription="Nothing"
    />,
  );
}

const button = () => screen.getByTestId("discovery-dismiss-selected") as HTMLButtonElement;

beforeEach(() => dismissChecks.mockReset());
afterEach(cleanup);

describe("DiscoveredChecksPanel bulk dismissal", () => {
  it("dismisses every selected suggestion after one confirmation", () => {
    renderPanel();
    expect(button().disabled).toBe(true);

    fireEvent.click(screen.getByTestId("discovery-select-all"));
    expect(button().textContent).toContain("Dismiss selected (3)");

    fireEvent.click(button());
    expect(dismissChecks).not.toHaveBeenCalled();
    const dialog = screen.getByTestId("discovery-dismiss-selected-dialog");
    expect(within(dialog).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "acme-1",
      "acme-2",
      "acme-3",
    ]);

    fireEvent.click(screen.getByTestId("discovery-dismiss-selected-confirm"));
    expect(dismissChecks).toHaveBeenCalledTimes(1);
    // The promoted row is not a suggestion any more: never dismissed.
    expect(dismissChecks.mock.calls[0][0]).toEqual(["uid-1", "uid-2", "uid-3"]);
  });

  it("dismisses nothing on cancel, and keeps the selection", () => {
    renderPanel();
    fireEvent.click(screen.getByTestId("discovery-select-all"));
    fireEvent.click(button());
    fireEvent.click(screen.getByTestId("discovery-dismiss-selected-cancel"));
    expect(dismissChecks).not.toHaveBeenCalled();
    expect(button().textContent).toContain("(3)");
  });

  it("shows a partial selection, then selects and clears the whole list", () => {
    renderPanel();
    const all = screen.getByTestId("discovery-select-all");
    fireEvent.click(screen.getAllByTestId("discovery-check-select")[0]);
    expect(all.getAttribute("data-state")).toBe("indeterminate");
    fireEvent.click(all);
    expect(all.getAttribute("data-state")).toBe("checked");
    fireEvent.click(all);
    expect(all.getAttribute("data-state")).toBe("unchecked");
    expect(button().disabled).toBe(true);
  });

  it("offers no selection on a list without a new suggestion", () => {
    renderPanel([row(1, { state: "dismissed" })]);
    expect(screen.getByTestId("discovery-check-row")).toBeTruthy();
    expect(screen.queryByTestId("discovery-select-all")).toBeNull();
    expect(screen.queryByTestId("discovery-dismiss-selected")).toBeNull();
  });
});
