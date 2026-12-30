/**
 * @vitest-environment jsdom
 *
 * #1959: the button scrolls away with the header, so its tooltip and the
 * dialog tell the shortcut that opens the report from anywhere.
 */
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";

import "@/i18n";
import { TooltipProvider } from "@/components/ui/tooltip";
import { FeedbackButton } from "./FeedbackButton";
import { FeedbackDialog } from "./FeedbackDialog";

const KEYS = ["Ctrl/Cmd", "Shift", "B"];

function keysIn(element: HTMLElement): (string | null)[] {
  const [shortcut] = within(element).getAllByTestId("feedback-shortcut");
  return Array.from(shortcut.querySelectorAll("kbd")).map((kbd) => kbd.textContent);
}

beforeAll(() => {
  // Radix measures the tooltip; jsdom has no ResizeObserver.
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
});

afterEach(cleanup);

describe("bug report shortcut hint", () => {
  it("is in the tooltip of the button", async () => {
    render(
      <TooltipProvider delayDuration={0}>
        <FeedbackButton onClick={() => undefined} />
      </TooltipProvider>,
    );
    expect(screen.queryByTestId("feedback-tooltip")).toBeNull();

    fireEvent.focus(screen.getByTestId("feedback-button"));

    expect(keysIn(await screen.findByTestId("feedback-tooltip"))).toEqual(KEYS);
  });

  it("is in the dialog", () => {
    render(
      <FeedbackDialog
        open
        onOpenChange={() => undefined}
        screenshot={null}
        isCapturing={false}
        onSubmit={async () => undefined}
      />,
    );

    expect(keysIn(screen.getByTestId("feedback-description"))).toEqual(KEYS);
  });
});
