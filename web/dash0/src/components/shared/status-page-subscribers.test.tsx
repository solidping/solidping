/**
 * @vitest-environment jsdom
 *
 * The "Follows" column: what each subscription follows, and which rows can be
 * edited (spec 2027-01-01-07).
 */
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import "@/i18n";
import type { StatusPageSubscriber } from "@/api/hooks";
import { StatusPageSubscribers } from "./status-page-subscribers";

const row = (fields: Partial<StatusPageSubscriber>): StatusPageSubscriber => ({
  uid: JSON.stringify(fields),
  email: "",
  channel: "webhook",
  scope: "page",
  componentUids: null,
  confirmed: true,
  createdAt: "2027-01-01T00:00:00Z",
  ...fields,
});

const rows = [
  row({}),
  row({ channel: "slack", componentUids: ["c1"] }),
  row({ componentUids: ["c1", "c2", "c3", "gone"] }),
  row({ componentUids: [] }),
  row({ scope: "incident", incidentUid: "i1" }),
  row({ channel: "email", email: "alice@acme.com", componentUids: ["c3"] }),
];

vi.mock("@tanstack/react-router", () => ({
  Link: ({
    children,
    "data-testid": testId,
  }: {
    children: ReactNode;
    "data-testid"?: string;
  }) => (
    <a href="#edit" data-testid={testId}>
      {children}
    </a>
  ),
}));
vi.mock("@/contexts/AuthContext", () => ({
  useAuth: () => ({ user: { isAdmin: true } }),
}));
vi.mock("@/api/hooks", () => ({
  useStatusPage: () => ({
    data: {
      sections: [
        {
          uid: "s1",
          name: "Services",
          position: 1,
          resources: [
            { uid: "c1", publicName: "API", position: 1 },
            { uid: "c2", publicName: "Dashboard", position: 2 },
            { uid: "c3", position: 3 },
          ],
        },
      ],
    },
  }),
  useStatusPageSubscribers: () => ({
    data: { subscribers: rows, count: rows.length },
  }),
  useDeleteStatusPageSubscriber: () => ({}),
  useCreateEndpointSubscriber: () => ({}),
}));

afterEach(cleanup);

describe("status page subscribers", () => {
  it("says what each subscription follows", () => {
    render(<StatusPageSubscribers org="acme" statusPageUid="p1" />);

    const follows = screen.getAllByTestId("subscriber-follows");
    expect(follows.map((cell) => cell.textContent)).toEqual([
      "Whole page",
      "API",
      "APIDashboard+ 2",
      "No component",
      "One incident",
      "Unnamed component",
    ]);
    expect(follows[2].title).toBe(
      "API, Dashboard, Unnamed component, Unnamed component",
    );
  });

  it("edits webhook and Slack rows only", () => {
    render(<StatusPageSubscribers org="acme" statusPageUid="p1" />);

    const editable = screen
      .getAllByTestId("subscriber-row")
      .map((tr) => within(tr).queryByTestId("subscriber-row-edit") !== null);
    expect(editable).toEqual([true, true, true, true, false, false]);
  });
});
