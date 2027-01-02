/**
 * @vitest-environment jsdom
 *
 * Spec 2027-01-02-02: the page and the form of an alert source.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";

import type { Integration } from "@/api/hooks";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  AlertSourceIncidentsCard,
  AlertSourceSetupCard,
  AlertSourceSilentWarning,
} from "./alert-source-cards";
import { AlertSourcePanel } from "./alert-source-panel";

const api = vi.hoisted(() => ({
  integrations: undefined as unknown,
  settings: undefined as unknown,
  policies: undefined as unknown,
  incidents: {} as Record<string, unknown>,
}));

vi.mock("@/api/hooks", async (orig) => ({
  ...(await orig<typeof import("@/api/hooks")>()),
  useIntegrations: () => ({ data: api.integrations }),
  useOrgSettings: () => ({ data: api.settings }),
  useEscalationPolicies: () => ({ data: api.policies }),
  useIncidents: () => api.incidents,
}));
vi.mock("@/contexts/LiveEventsContext", () => ({ useLiveSubscription: () => undefined }));
vi.mock("@tanstack/react-router", async (orig) => ({
  ...(await orig<typeof import("@tanstack/react-router")>()),
  useParams: () => ({ org: "acme" }),
  Link: (props: {
    children: ReactNode;
    search?: object;
    className?: string;
    "data-testid"?: string;
  }) => (
    <a
      className={props.className}
      data-testid={props["data-testid"]}
      data-search={JSON.stringify(props.search)}
    >
      {props.children}
    </a>
  ),
}));

const source: Integration = {
  uid: "src-1",
  slug: "prod-alerts",
  type: "alerts",
  name: "acme alerts",
  enabled: true,
  isDefault: false,
  settings: { token: "spa_secret" },
  createdAt: "2027-01-02T09:00:00Z",
  updatedAt: "2027-01-02T09:00:00Z",
};

beforeEach(() => {
  api.integrations = [source];
  api.settings = {};
  api.policies = [];
  api.incidents = {};
});
afterEach(() => cleanup());

function openTab(tool: string) {
  const tab = screen.getByTestId(`alert-tool-${tool}`);
  fireEvent.mouseDown(tab);
  fireEvent.click(tab);
}

describe("AlertSourceSetupCard", () => {
  it("shows the address, and a configuration for each tool", () => {
    render(<AlertSourceSetupCard org="acme" integration={source} />);
    expect(screen.getByTestId("alert-source-address").textContent).toContain(
      "/api/v1/alerts/acme/prod-alerts",
    );
    expect(screen.getByTestId("alert-config-alertmanager")).toBeTruthy();
    for (const tool of ["grafana", "datadog", "openobserve", "other"]) {
      openTab(tool);
      expect(screen.getByTestId(`alert-tool-note-${tool}`)).toBeTruthy();
    }
  });

  it("tells a member why the token is not there", () => {
    render(
      <AlertSourceSetupCard
        org="acme"
        integration={{ ...source, masked: true, settings: { token: "****" } }}
      />,
    );
    expect(screen.getByTestId("alert-source-token-hidden")).toBeTruthy();
    expect(screen.queryByTestId("alert-source-token")).toBeNull();
  });
});

describe("AlertSourceIncidentsCard", () => {
  it("says that no alert was received yet", () => {
    api.incidents = { data: { data: [] } };
    render(<AlertSourceIncidentsCard org="acme" integrationUid="src-1" />);
    expect(screen.getByTestId("alert-source-no-alert")).toBeTruthy();
    expect(screen.queryByTestId("alert-source-all-incidents")).toBeNull();
  });

  it("shows the last incident and links to all of them", () => {
    api.incidents = {
      data: {
        data: [{ uid: "i1", title: "Disk full", state: "active", startedAt: "2027-01-02T09:00:00Z" }],
      },
    };
    render(
      <TooltipProvider>
        <AlertSourceIncidentsCard org="acme" integrationUid="src-1" />
      </TooltipProvider>,
    );
    expect(screen.getByTestId("alert-source-last-link").textContent).toBe("Disk full");
    expect(screen.getByTestId("alert-source-all-incidents").dataset.search).toContain(
      '"integrationUid":"src-1"',
    );
  });

  it("says when the incidents could not be loaded", () => {
    api.incidents = { isError: true };
    render(<AlertSourceIncidentsCard org="acme" integrationUid="src-1" />);
    expect(screen.getByTestId("alert-source-incidents-failed")).toBeTruthy();
    expect(screen.queryByTestId("alert-source-no-alert")).toBeNull();
  });
});

describe("AlertSourceSilentWarning", () => {
  const warned = (integration = source) => {
    render(<AlertSourceSilentWarning org="acme" integration={integration} />);
    return screen.queryByTestId("alert-source-silent") !== null;
  };

  it("warns without default channel nor policy", () => {
    api.integrations = [source, { ...source, uid: "c1", type: "slack", isDefault: false }];
    expect(warned()).toBe(true);
  });

  it("warns when the only policy was deleted", () => {
    expect(warned({ ...source, settings: { escalationPolicyUid: "gone" } })).toBe(true);
  });

  it("says nothing with a default channel", () => {
    api.integrations = [source, { ...source, uid: "c1", type: "slack", isDefault: true }];
    expect(warned()).toBe(false);
  });

  it("says nothing with a policy on the source or the organization", () => {
    api.policies = [{ uid: "p1", name: "Night" }];
    expect(warned({ ...source, settings: { escalationPolicyUid: "p1" } })).toBe(false);
    cleanup();
    api.settings = { defaultEscalationPolicyUid: "p1" };
    expect(warned()).toBe(false);
  });

  it("waits for the answers before it warns", () => {
    api.settings = undefined;
    expect(warned()).toBe(false);
  });
});

describe("AlertSourcePanel", () => {
  const label = (settings: Record<string, unknown>) => {
    render(<AlertSourcePanel settings={settings} onChange={() => undefined} />);
    return screen.getByTestId("ch-alert-policy").textContent;
  };

  it("names the policy of the source", () => {
    api.policies = [{ uid: "p1", name: "Night" }];
    expect(label({ escalationPolicyUid: "p1" })).toContain("Night");
  });

  it("tells a deleted policy from the one of the organization", () => {
    const own = label({});
    cleanup();
    expect(label({ escalationPolicyUid: "gone" })).not.toBe(own);
  });
});
