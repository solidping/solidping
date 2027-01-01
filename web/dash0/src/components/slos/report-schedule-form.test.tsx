/**
 * @vitest-environment jsdom
 *
 * Spec 2027-01-01-05: a viewer gets the number of recipients of a report
 * schedule, not their addresses. The form must not show that as a schedule
 * without recipients, nor let it be saved with an empty list.
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import "@/i18n";

import type { ReportSchedule } from "@/api/hooks";

vi.mock("@/components/shared/check-multi-picker", () => ({ CheckMultiPicker: () => null }));

vi.stubGlobal(
  "ResizeObserver",
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
);

import { ReportScheduleForm } from "./report-schedule-form";

afterEach(cleanup);

function renderForm(recipients: string[], recipientCount: number) {
  const onSubmit = vi.fn();
  const initial: ReportSchedule = {
    uid: "r1",
    name: "Acme digest",
    frequency: "monthly",
    timezone: "UTC",
    recipients,
    recipientCount,
    checkUids: [],
    checkGroupUids: [],
    includeSlos: true,
    enabled: true,
    createdAt: "2027-01-01T00:00:00Z",
    updatedAt: "2027-01-01T00:00:00Z",
  };
  render(
    <ReportScheduleForm org="acme" mode="edit" initial={initial} onSubmit={onSubmit} onCancel={() => {}} />,
  );
  return onSubmit;
}

describe("ReportScheduleForm recipients", () => {
  it("shows the count when the addresses are withheld, and cannot be saved", () => {
    const onSubmit = renderForm([], 2);
    expect(screen.getByTestId("report-recipient-count").textContent).toBe("2 recipients");
    expect(screen.queryByTestId("report-recipients")).toBeNull();
    expect((screen.getByTestId("report-submit") as HTMLButtonElement).disabled).toBe(true);
    fireEvent.submit(screen.getByTestId("report-schedule-form"));
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("shows the editable list to a member who gets the addresses", () => {
    const onSubmit = renderForm(["ops@acme.example"], 1);
    expect(screen.queryByTestId("report-recipient-count")).toBeNull();
    expect(screen.getByTestId("report-recipients").textContent).toContain("ops@acme.example");
    fireEvent.submit(screen.getByTestId("report-schedule-form"));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ recipients: ["ops@acme.example"] }));
  });

  it("keeps the empty list of a schedule that really has no recipient", () => {
    renderForm([], 0);
    expect(screen.queryByTestId("report-recipient-count")).toBeNull();
    expect(screen.getByTestId("report-recipients")).toBeTruthy();
  });
});
