/**
 * @vitest-environment jsdom
 *
 * Spec 2026-12-17-02: collapsible sidebar groups.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

const mocks = vi.hoisted(() => ({
  apiFetch: vi.fn(),
  pathname: "/orgs/acme",
}));

vi.mock("@/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/client")>()),
  apiFetch: mocks.apiFetch,
  getToken: () => "test-token",
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...rest }: { children: ReactNode; to: string }) => (
    <a href={rest.to}>{children}</a>
  ),
  useLocation: () => ({ pathname: mocks.pathname }),
  useNavigate: () => vi.fn(),
  useParams: () => ({ org: "acme" }),
}));
vi.mock("@/contexts/AuthContext", () => ({
  useAuth: () => ({
    user: { isAdmin: true, isSuperAdmin: true },
    logout: vi.fn(),
    organizations: [],
    switchOrg: vi.fn(),
  }),
  useOrganizationIdentity: () => ({ name: "Acme" }),
}));
vi.mock("@/api/public-config", () => ({ useRunMode: () => "prod" }));
vi.mock("react-i18next", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-i18next")>()),
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) =>
      opts?.group ? `${key}:${opts.group}` : key,
  }),
}));
vi.mock("@/components/shared/language-switcher", () => ({ LanguageSwitcher: () => null }));
vi.mock("@/components/ui/theme-toggle", () => ({ ThemeToggle: () => null }));
vi.mock("@/components/layout/live-status-dot", () => ({ LiveStatusDot: () => null }));
vi.mock("@/components/layout/github-star-link", () => ({ GitHubStarLink: () => null }));
vi.mock("@/components/layout/setup-guide-link", () => ({ SetupGuideLink: () => null }));
vi.mock("@/components/layout/server-version-indicator", () => ({
  ServerVersionIndicator: () => null,
}));

const { ApiError } = await import("@/api/client");
const { SidebarProvider } = await import("@/components/ui/sidebar");
const { AppSidebar } = await import("./AppSidebar");

const STATE_URL = "/api/v1/me/ui-state/sidebar.groups";

function renderSidebar() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const tree = () => (
    <QueryClientProvider client={client}>
      <SidebarProvider>
        <AppSidebar />
      </SidebarProvider>
    </QueryClientProvider>
  );
  const view = render(tree());
  return {
    navigate: (pathname: string) => {
      mocks.pathname = pathname;
      view.rerender(tree());
    },
  };
}

const expanded = (name: string) =>
  screen.getByTestId(`sidebar-group-${name}-toggle`).getAttribute("aria-expanded");

const isContentClosed = (name: string) =>
  screen
    .getByTestId(`sidebar-group-${name}-toggle`)
    .closest("[data-slot='sidebar-group']")!
    .querySelector(":scope > div[data-state='closed']") !== null;

describe("AppSidebar collapsible groups", () => {
  let saved: Record<string, boolean> | null;

  beforeEach(() => {
    window.matchMedia = ((q: string) => ({
      matches: false,
      media: q,
      addEventListener: () => {},
      removeEventListener: () => {},
    })) as unknown as typeof window.matchMedia;
    vi.stubGlobal(
      "ResizeObserver",
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
    saved = null;
    mocks.pathname = "/orgs/acme";
    mocks.apiFetch.mockReset();
    mocks.apiFetch.mockImplementation(async (url: string, opts?: { method?: string; body?: string }) => {
      expect(url).toBe(STATE_URL);
      if (opts?.method === "PUT") return { value: JSON.parse(opts.body!) };
      if (saved === null) throw new ApiError(404, "NOT_FOUND", "nf");
      return { value: saved };
    });
  });
  afterEach(cleanup);

  it("starts with Alerting and Administration collapsed, others expanded", async () => {
    renderSidebar();
    await waitFor(() => expect(mocks.apiFetch).toHaveBeenCalled());
    expect(screen.getByTestId("sidebar-group-monitoring-toggle").getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByTestId("sidebar-group-public-status-toggle").getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByTestId("sidebar-group-alerting-toggle").getAttribute("aria-expanded")).toBe("false");
    expect(screen.getByTestId("sidebar-group-administration-toggle").getAttribute("aria-expanded")).toBe("false");
    expect(isContentClosed("alerting")).toBe(true);
    expect(isContentClosed("monitoring")).toBe(false);
  });

  it("toggling a group writes the ui-state map", async () => {
    renderSidebar();
    fireEvent.click(screen.getByTestId("sidebar-group-alerting-toggle"));
    await waitFor(() =>
      expect(mocks.apiFetch).toHaveBeenCalledWith(
        STATE_URL,
        expect.objectContaining({ method: "PUT", body: JSON.stringify({ alerting: true }) }),
      ),
    );
    await waitFor(() =>
      expect(screen.getByTestId("sidebar-group-alerting-toggle").getAttribute("aria-expanded")).toBe("true"),
    );
  });

  it("applies the saved state", async () => {
    saved = { "public-status": false, publicStatus: false, alerting: true };
    renderSidebar();
    await waitFor(() =>
      expect(screen.getByTestId("sidebar-group-alerting-toggle").getAttribute("aria-expanded")).toBe("true"),
    );
    expect(screen.getByTestId("sidebar-group-public-status-toggle").getAttribute("aria-expanded")).toBe("false");
  });

  it("opens the group of the active route on arrival whatever was saved", async () => {
    saved = { alerting: false };
    mocks.pathname = "/orgs/acme/on-call/123";
    renderSidebar();
    await waitFor(() => expect(mocks.apiFetch).toHaveBeenCalled());
    expect(screen.getByTestId("sidebar-group-alerting-toggle").getAttribute("aria-expanded")).toBe("true");
  });

  it("every click on the active route's group toggles it, and saves what is shown", async () => {
    mocks.pathname = "/orgs/acme/maintenance-windows";
    renderSidebar();
    await waitFor(() => expect(mocks.apiFetch).toHaveBeenCalled());
    const toggle = screen.getByTestId("sidebar-group-public-status-toggle");
    expect(expanded("public-status")).toBe("true");

    for (const shown of [false, true, false]) {
      mocks.apiFetch.mockClear();
      fireEvent.click(toggle);
      expect(expanded("public-status")).toBe(String(shown));
      expect(isContentClosed("public-status")).toBe(!shown);
      await waitFor(() =>
        expect(mocks.apiFetch).toHaveBeenCalledWith(
          STATE_URL,
          expect.objectContaining({
            method: "PUT",
            body: JSON.stringify({ publicStatus: shown }),
          }),
        ),
      );
    }
  });

  it("keeps the active group collapsed within the group, and reopens it on re-entry", async () => {
    mocks.pathname = "/orgs/acme/maintenance-windows";
    const { navigate } = renderSidebar();
    await waitFor(() => expect(mocks.apiFetch).toHaveBeenCalled());
    fireEvent.click(screen.getByTestId("sidebar-group-public-status-toggle"));
    expect(expanded("public-status")).toBe("false");

    navigate("/orgs/acme/status-pages");
    expect(expanded("public-status")).toBe("false");

    // Outside the group, the saved choice applies.
    navigate("/orgs/acme/checks");
    await waitFor(() => expect(expanded("public-status")).toBe("false"));

    navigate("/orgs/acme/status-pages");
    expect(expanded("public-status")).toBe("true");
  });
});
