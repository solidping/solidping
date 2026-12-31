import { Link } from "@tanstack/react-router";
import { AlertTriangle } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { AgentInfo } from "@/api/hooks";
import { CopyableCode } from "@/components/shared/copyable-code";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { badgeVariants } from "@/components/ui/badge";
import { LAN_SETTING, lanMismatch, needsLanSetting } from "@/lib/lan-access";
import { cn } from "@/lib/utils";

/** The networks the checks of an agent may reach, as it reports them. */
export function AgentLanAccess({
  agent,
  "data-testid": testId,
}: {
  agent: AgentInfo;
  "data-testid"?: string;
}) {
  const { t } = useTranslation(["org"]);
  const access = agent.lanAccess;

  return (
    <span data-testid={testId} data-mode={access?.mode ?? "not-reported"}>
      {t("privateLocations.lanAccess.label")}:{" "}
      {access?.mode === "list" && access.networks.join() === "public" ? (
        t("privateLocations.lanAccess.publicOnly")
      ) : access?.mode === "list" ? (
        <code className="break-all rounded bg-muted px-1.5 py-0.5 text-xs">{access.networks.join(", ")}</code>
      ) : access?.mode === "all" ? (
        t("privateLocations.lanAccess.all")
      ) : access?.mode === "default-all" ? (
        t("privateLocations.lanAccess.defaultAll")
      ) : (
        t("privateLocations.lanAccess.notReported")
      )}
    </span>
  );
}

/**
 * Says that agents reach the whole local network without their operator having
 * chosen it, until July 1, 2027. Not dismissible: it goes away when the setting
 * is added on the agents. `names` lists them where there can be several.
 */
export function LanAccessWarning({
  agents,
  names = false,
  "data-testid": testId,
}: {
  agents: AgentInfo[];
  names?: boolean;
  "data-testid"?: string;
}) {
  const { t } = useTranslation(["org"]);
  const concerned = agents.filter(needsLanSetting);
  if (concerned.length === 0) return null;

  return (
    <Alert variant="warning" data-testid={testId}>
      <AlertTitle>
        {names ? t("privateLocations.lanAccess.bannerTitle") : t("privateLocations.lanAccess.warningTitle")}
      </AlertTitle>
      <AlertDescription className="space-y-2">
        <p>{t("privateLocations.lanAccess.warning")}</p>
        {names && (
          <p>
            {t("privateLocations.lanAccess.agents", {
              names: concerned.map((agent) => agent.name).join(", "),
            })}
          </p>
        )}
        <p>{t("privateLocations.lanAccess.setting")}</p>
        <CopyableCode code={`${LAN_SETTING}=all`} data-testid={testId && `${testId}-setting`} />
      </AlertDescription>
    </Alert>
  );
}

/** The agents of a location share its checks, and some of them reach less:
 * names them, and gives the line that makes them alike. Only the operator of an
 * agent can change it. */
export function LanAccessMismatch({ agents }: { agents: AgentInfo[] }) {
  const { t } = useTranslation(["org", "checks"]);
  const mismatch = lanMismatch(agents);
  if (!mismatch) return null;

  return (
    <Alert variant="warning" data-testid="lan-access-mismatch">
      <AlertTitle className="line-clamp-none">{t("privateLocations.lanAccess.mismatchTitle")}</AlertTitle>
      <AlertDescription className="space-y-2">
        <p>{t("privateLocations.lanAccess.mismatch")}</p>
        <p data-testid="lan-access-mismatch-agents">
          {t("privateLocations.lanAccess.mismatchAgents", {
            names: mismatch.agents.map((agent) => agent.name).join(", "),
          })}
        </p>
        <CopyableCode code={`${LAN_SETTING}=${mismatch.setting}`} data-testid="lan-access-mismatch-setting" />
        <p>{t("privateLocations.lanAccess.mismatchRunOn", { runOn: t("checks:agentChoice.label") })}</p>
      </AlertDescription>
    </Alert>
  );
}

/** The same warning in the list of locations, as a link to the page that says
 * what to do. */
export function LanAccessMismatchBadge({
  org,
  slug,
  agents,
}: {
  org: string;
  slug: string;
  agents: AgentInfo[];
}) {
  const { t } = useTranslation(["org"]);
  if (!lanMismatch(agents)) return null;

  return (
    <Link
      to="/orgs/$org/organization/private-locations/regions/$slug"
      params={{ org, slug }}
      className={cn(badgeVariants({ variant: "warning" }), "gap-1 hover:underline")}
      data-testid={`lan-access-mismatch-badge-${slug}`}
    >
      <AlertTriangle className="h-3 w-3 shrink-0" />
      {t("privateLocations.lanAccess.mismatchBadge")}
    </Link>
  );
}
