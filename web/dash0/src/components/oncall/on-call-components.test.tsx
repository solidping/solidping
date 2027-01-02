/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { Event, OnCallSchedule } from "@/api/hooks";
import i18n from "@/i18n";

const { OnCallCalendar } = await import("./on-call-calendar");
const { OnCallHoursField } = await import("./on-call-hours-field");
const { useOnCallNow } = await import("./on-call-now");
const { WaitingPageText } = await import("./waiting-page-text");

afterEach(cleanup);
await i18n.changeLanguage("en");

function Now({ schedule, all }: { schedule: OnCallSchedule; all?: OnCallSchedule[] }) {
  const onCallNow = useOnCallNow();
  return <p>{onCallNow(schedule, all)}</p>;
}

describe("useOnCallNow", () => {
  const base = { uid: "office", name: "Office", timezone: "UTC" } as OnCallSchedule;
  const nights = { uid: "nights", name: "Nights and weekends" } as OnCallSchedule;
  const dave = { uid: "u1", name: "Dave", email: "dave@acme.com" };

  it.each([
    ["Dave", { currentlyOnCall: dave }],
    ["Dave", { currentlyOnCall: { ...dave, scheduleUid: "office" } }],
    ["Dave, via Nights and weekends", { currentlyOnCall: { ...dave, scheduleUid: "nights" } }],
    ["dave@acme.com", { currentlyOnCall: { ...dave, name: "" } }],
    ["No one on call", {}],
  ])("says %s", (text, patch) => {
    render(<Now schedule={{ ...base, ...patch }} all={[base, nights]} />);
    expect(screen.getByText(text)).toBeTruthy();
  });

  it("says when somebody is on call again", () => {
    render(<Now schedule={{ ...base, nextActiveAt: "2027-01-11T09:00:00Z" }} />);
    expect(screen.getByText(/^Nobody, resumes .*Monday.*09:00/)).toBeTruthy();
  });
});

describe("WaitingPageText", () => {
  it("names the schedule and the opening in its timezone", () => {
    const event = {
      createdAt: "2027-01-09T02:14:00Z",
      payload: {
        schedule_name: "Bureau",
        timezone: "Europe/Paris",
        waits_until: "2027-01-11T08:00:00Z",
      },
    } as unknown as Event;
    render(<WaitingPageText event={event} />);
    expect(screen.getByTestId("event-detail-waiting").textContent).toMatch(
      /^Bureau: nobody on call, the page waits until Monday.*09:00/,
    );
  });

  it("says nothing without a time", () => {
    const { container } = render(<WaitingPageText event={{ payload: {} } as Event} />);
    expect(container.textContent).toBe("");
  });
});

describe("OnCallCalendar", () => {
  it("names the hours without anybody, and the overrides", () => {
    render(
      <OnCallCalendar
        timezone="UTC"
        names={new Map([["u1", "Dave"]])}
        slots={[
          { userUid: "u1", from: "2027-01-08T00:00:00Z", to: "2027-01-08T09:00:00Z" },
          { userUid: "u1", overrideUid: "o1", from: "2027-01-08T09:00:00Z", to: "2027-01-08T10:00:00Z" },
          { userUid: null, from: "2027-01-08T10:00:00Z", to: "2027-01-09T00:00:00Z" },
          { userUid: "gone", from: "2027-01-09T00:00:00Z", to: "2027-01-10T00:00:00Z" },
        ]}
      />,
    );
    const titles = screen.getAllByTestId("oncall-calendar-segment").map((s) => s.title);
    expect(titles).toEqual([
      "00:00 - 09:00 Dave",
      "09:00 - 10:00 Dave (override)",
      "10:00 - 24:00 Nobody",
      "00:00 - 24:00 gone",
    ]);
    expect(screen.getAllByTestId("oncall-calendar-day")).toHaveLength(2);
    expect(screen.getByTestId("oncall-calendar-legend").textContent).toContain("Nobody");
  });
});

describe("OnCallHoursField", () => {
  const setup = (activeHours: Parameters<typeof OnCallHoursField>[0]["value"]["activeHours"]) => {
    const onChange = vi.fn();
    render(
      <OnCallHoursField
        value={{ activeHours, offHoursScheduleUid: "nights" }}
        onChange={onChange}
        candidates={[{ uid: "nights", name: "Nights" } as OnCallSchedule]}
      />,
    );
    return onChange;
  };
  const office = { days: [0, 1], from: "09:00", to: "18:00" };

  it("starts from office hours, and always clears the next schedule", () => {
    fireEvent.click(
      (setup(null), screen.getByTestId("oncall-hours-certain")),
    );
    expect(screen.queryByTestId("oncall-hours-range")).toBeNull();
    cleanup();

    const onChange = setup([office]);
    fireEvent.click(screen.getByTestId("oncall-hours-always"));
    expect(onChange).toHaveBeenLastCalledWith({ activeHours: null, offHoursScheduleUid: null });
  });

  it("edits days, times and ranges", () => {
    const onChange = setup([office, { days: [], from: "08:00", to: "12:00" }]);
    const last = () => onChange.mock.lastCall?.[0].activeHours;
    expect(screen.getByRole("alert").textContent).toBe("Pick at least one day.");

    fireEvent.click(screen.getByTestId("oncall-hours-0-day-0"));
    expect(last()[0].days).toEqual([1]);
    fireEvent.click(screen.getByTestId("oncall-hours-0-day-6"));
    expect(last()[0].days).toEqual([0, 1, 6]);
    fireEvent.change(screen.getByTestId("oncall-hours-0-from"), { target: { value: "10:00" } });
    expect(last()[0].from).toBe("10:00");
    fireEvent.change(screen.getByTestId("oncall-hours-0-to"), { target: { value: "17:30" } });
    expect(last()[0].to).toBe("17:30");
    fireEvent.click(screen.getByTestId("oncall-hours-add"));
    expect(last()).toHaveLength(3);
    fireEvent.click(screen.getByTestId("oncall-hours-1-remove"));
    expect(last()).toEqual([office]);
  });
});
