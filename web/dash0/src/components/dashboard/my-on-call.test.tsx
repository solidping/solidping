/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import i18n from "@/i18n";

const hours = [{ days: [0], from: "09:00", to: "18:00" }];
const schedules = [
  {
    uid: "office",
    name: "Office",
    timezone: "UTC",
    userUids: ["ada"],
    activeHours: hours,
    offHoursScheduleUid: "nights",
    currentlyOnCall: { uid: "dave", name: "Dave", email: "dave@acme.com", scheduleUid: "nights" },
  },
  { uid: "nights", name: "Nights", timezone: "UTC", userUids: ["dave", "eve"] },
  { uid: "other", name: "Other", timezone: "UTC", userUids: ["ada"] },
];
const user = vi.hoisted(() => ({ email: "" }));

vi.mock("@/api/hooks", () => ({
  useOnCallSchedules: () => ({ data: schedules }),
  useMembers: () => ({
    data: {
      data: ["ada", "dave", "eve", "zoe"].map((n) => ({ userUid: n, email: `${n}@acme.com` })),
    },
  }),
}));
vi.mock("@/contexts/AuthContext", () => ({ useAuth: () => ({ user }) }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children: React.ReactNode }) => <span>{children}</span>,
}));

const { MyOnCallWidget } = await import("./my-on-call");
await i18n.changeLanguage("en");
afterEach(cleanup);

const rowsFor = (name: string) => {
  user.email = `${name}@acme.com`;
  render(<MyOnCallWidget org="acme" />);
  return screen.queryAllByTestId("my-on-call-row").map((row) => row.textContent);
};

describe("MyOnCallWidget", () => {
  it("lists the schedules that reach me through the one that takes over", () => {
    expect(rowsFor("eve")).toEqual(["OfficeDave, via Nights", "NightsNo one on call"]);
  });

  it("says when I am on call through another schedule", () => {
    expect(rowsFor("dave")[0]).toBe("OfficeOn call now");
  });

  it("does not list a schedule that never reaches me", () => {
    expect(rowsFor("ada")).toEqual(["OfficeDave, via Nights", "OtherNo one on call"]);
    cleanup();
    expect(rowsFor("zoe")).toEqual([]);
  });
});
