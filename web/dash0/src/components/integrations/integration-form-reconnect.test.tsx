/**
 * @vitest-environment jsdom
 *
 * Installing over an existing Slack, Discord or Teams integration can move the
 * organization's alerts to another workspace, so the API asks for an admin. The
 * form hides those buttons below admin, and names the rule when the API still
 * answers 403 (a role can change while the page is open).
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import type { Integration } from "@/api/hooks";
import { TooltipProvider } from "@/components/ui/tooltip";
import { IntegrationForm } from "./integration-form";

const api = vi.hoisted(() => ({
  startSlackInstall: vi.fn(),
  startDiscordInstall: vi.fn(),
  startLink: vi.fn(),
}));

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));
vi.mock("@/api/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/hooks")>()),
  startSlackInstall: api.startSlackInstall,
  startDiscordInstall: api.startDiscordInstall,
  useStartMSTeamsLink: () => ({ mutateAsync: api.startLink, isPending: false }),
  useMSTeamsBotStatus: () => ({ data: undefined }),
  useMSTeamsBotDestinations: () => ({ data: undefined, isLoading: false, isError: false }),
  useSlackDestinations: () => ({ data: undefined, isLoading: false, isError: false }),
}));
vi.mock("@/api/public-config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/public-config")>()),
  useDiscordBotEnabled: () => true,
}));

function renderForm(type: string, settings: Record<string, unknown>, canManage: boolean) {
  const initial = {
    uid: "int-1",
    type,
    name: "Alerts",
    enabled: true,
    isDefault: false,
    settings,
    createdAt: "2026-12-29T00:00:00Z",
    updatedAt: "2026-12-29T00:00:00Z",
  } as unknown as Integration;

  render(
    <QueryClientProvider client={new QueryClient()}>
      <TooltipProvider>
        <IntegrationForm
          type={initial.type}
          initial={initial}
          onChange={vi.fn()}
          org="acme"
          channelUid="int-1"
          canManage={canManage}
        />
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

const cases = [
  {
    name: "Slack, not connected",
    type: "slack",
    settings: {},
    panel: "slack-not-connected",
    button: "slack-install",
    call: api.startSlackInstall,
  },
  {
    name: "Slack, reinstall",
    type: "slack",
    settings: { team_id: "T-ACME", scopes: ["chat:write"] },
    panel: "slack-dm-reinstall",
    button: "slack-dm-reinstall-button",
    call: api.startSlackInstall,
  },
  {
    name: "Discord",
    type: "discord",
    settings: {},
    panel: "discord-not-connected",
    button: "discord-install",
    call: api.startDiscordInstall,
  },
  {
    name: "Teams",
    type: "msteams-bot",
    settings: {},
    panel: "msteams-bot-panel",
    button: "msteams-bot-connect",
    call: api.startLink,
  },
];

describe("IntegrationForm reconnect", () => {
  beforeEach(() => vi.clearAllMocks());
  afterEach(() => cleanup());

  it.each(cases)("$name: hidden below admin", async ({ type, settings, panel, button }) => {
    renderForm(type, settings, false);

    expect(await screen.findByTestId(panel)).toBeTruthy();
    expect(screen.queryByTestId(button)).toBeNull();
  });

  it.each(cases)("$name: a 403 names the admin rule", async ({ type, settings, button, call }) => {
    call.mockRejectedValueOnce(new ApiError("Admin access required", "FORBIDDEN", undefined, 403));
    renderForm(type, settings, true);

    fireEvent.click(await screen.findByTestId(button));
    await waitFor(() => expect(toast.error).toHaveBeenCalledTimes(1));
    const refused = vi.mocked(toast.error).mock.calls[0][0];
    expect(refused).toMatch(/adminOnlyNote|Only organization administrators/);

    // Any other failure keeps its own message.
    call.mockRejectedValueOnce(new ApiError("boom", "INTERNAL_ERROR", undefined, 500));
    fireEvent.click(screen.getByTestId(button));
    await waitFor(() => expect(toast.error).toHaveBeenCalledTimes(2));
    expect(vi.mocked(toast.error).mock.calls[1][0]).not.toBe(refused);
  });
});
