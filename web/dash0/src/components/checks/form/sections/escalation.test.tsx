/**
 * @vitest-environment jsdom
 *
 * Component tests for EscalationSelect's "Inherit" label: the chain it names
 * (group, parent groups, org default) for both variants, and that it claims
 * "nothing" only when everything is loaded and no level has a policy. The
 * default comes from the policies list (isDefault), never from the admin-only
 * org settings.
 */
import type { ComponentProps, PropsWithChildren } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
// The picker's labels went through i18n; without the real instance every
// t() returns its own key and the assertions below compare against those.
// Same import the other component tests use (e.g. demo-banner.test.tsx).
import "@/i18n";
import { EscalationSelect } from "./escalation";
import type { CheckGroup, EscalationPolicy } from "@/api/hooks";

const mocks = vi.hoisted(() => ({
  useEscalationPolicies: vi.fn(),
  useOrgSettings: vi.fn(),
  useCreateEscalationPolicy: vi.fn(),
}));

vi.mock("@/api/hooks", () => ({
  useEscalationPolicies: mocks.useEscalationPolicies,
  useOrgSettings: mocks.useOrgSettings,
  useCreateEscalationPolicy: mocks.useCreateEscalationPolicy,
}));

// EscalationSelect's footer note links to "Manage policies" via
// @tanstack/react-router's <Link>, which needs a <RouterProvider> in scope.
// That link isn't under test here — stub it to a plain anchor so the
// component can render standalone.
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...props }: PropsWithChildren<Record<string, unknown>>) => (
    <a {...props}>{children}</a>
  ),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const ORG_POLICY: EscalationPolicy = {
  uid: "policy-org-default",
  name: "Org Default Policy",
  repeatMax: 0,
  stepCount: 1,
  isDefault: true,
};

const GROUP_POLICY: EscalationPolicy = {
  uid: "policy-group",
  name: "Group Policy",
  repeatMax: 0,
  stepCount: 1,
};

const GROUP: CheckGroup = {
  uid: "group-1",
  name: "Some Group",
  slug: "some-group",
  sortOrder: 0,
  checkCount: 0,
  escalationPolicyUid: GROUP_POLICY.uid,
  createdAt: "",
  updatedAt: "",
};

const SUB_GROUP: CheckGroup = {
  ...GROUP,
  uid: "group-2",
  slug: "sub-group",
  parentUid: GROUP.uid,
  escalationPolicyUid: null,
};

function setup(policies: EscalationPolicy[] | undefined = [ORG_POLICY, GROUP_POLICY]) {
  mocks.useEscalationPolicies.mockReturnValue({ data: policies });
  mocks.useCreateEscalationPolicy.mockReturnValue({ mutateAsync: vi.fn() });
}

function label(props: Partial<ComponentProps<typeof EscalationSelect>> = {}) {
  render(<EscalationSelect org="test" value="" onChange={() => {}} {...props} />);
  return screen.getByTestId("escalation-policy-select").textContent;
}

const INHERITS = (name: string) => `Inherit — currently: ${name}`;

describe("EscalationSelect variant='check'", () => {
  it("names the org default without reading the org settings", () => {
    setup();
    expect(label({ checkGroups: [] })).toBe(INHERITS(ORG_POLICY.name));
    expect(mocks.useOrgSettings).not.toHaveBeenCalled();
  });

  it("names the group's policy, or a parent group's", () => {
    setup();
    expect(label({ checkGroupUid: GROUP.uid, checkGroups: [GROUP] })).toBe(
      INHERITS(GROUP_POLICY.name),
    );
    cleanup();
    expect(label({ checkGroupUid: SUB_GROUP.uid, checkGroups: [GROUP, SUB_GROUP] })).toBe(
      INHERITS(GROUP_POLICY.name),
    );
  });

  it("marks a silent inherited policy", () => {
    setup([{ ...ORG_POLICY, stepCount: 0 }]);
    expect(label()).toContain(`${ORG_POLICY.name} (`);
  });

  it('says "nothing" when there is no policy at any level', () => {
    setup([{ ...GROUP_POLICY }]);
    expect(label()).toBe(INHERITS("nothing"));
  });

  it('reads just "Inherit" while loading or after a failed request', () => {
    setup();
    mocks.useEscalationPolicies.mockReturnValue({ data: undefined });
    expect(label()).toBe("Inherit");
    cleanup();
    setup();
    expect(label({ checkGroupUid: GROUP.uid })).toBe("Inherit");
  });
});

describe("EscalationSelect variant='group'", () => {
  it("shows the parent's policy, walking up from it", () => {
    setup();
    expect(
      label({ variant: "group", parentGroupUid: SUB_GROUP.uid, checkGroups: [GROUP, SUB_GROUP] }),
    ).toBe(INHERITS(GROUP_POLICY.name));
  });

  it("shows the default without a parent, ignoring checkGroupUid", () => {
    setup();
    expect(
      label({
        variant: "group",
        parentGroupUid: "",
        checkGroupUid: GROUP.uid,
        checkGroups: [GROUP],
      }),
    ).toBe(INHERITS(ORG_POLICY.name));
    expect(mocks.useOrgSettings).not.toHaveBeenCalled();
  });
});
