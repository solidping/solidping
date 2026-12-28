import { Link } from "@tanstack/react-router";
import { WifiOff } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Check } from "@/api/hooks";
import { AgentWarnings } from "@/components/checks/agent-warnings";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { isAgentFinding } from "@/lib/check-agent";

/**
 * On a check page: the one agent the check runs on, and why it has no data
 * when that agent is away (spec 2026-12-28-01).
 */
export function CheckAgentNotice({ org, check, isAdmin }: { org: string; check: Check; isAdmin: boolean }) {
  const { t } = useTranslation("checks");
  const { agent } = check;
  const warnings = (check.regionWarnings ?? []).filter(isAgentFinding);
  const name = agent ? agent.name || agent.uid.slice(0, 8) : "";
  const away = agent !== undefined && agent.status !== "online";

  return (
    <>
      {agent && (
        <div className="flex flex-wrap items-center gap-2 text-sm" data-testid="check-runs-on">
          <span>{t("agentChoice.runsOn", { agent: name })}</span>
          <Badge variant={away ? "destructive" : "success"} data-testid="check-runs-on-status" data-status={agent.status}>
            {t(`agentChoice.status.${agent.status}`)}
          </Badge>
        </div>
      )}
      {away && (
        <Alert variant="warning" data-testid="check-agent-away">
          <WifiOff />
          <AlertTitle>{t(`agentChoice.away.${agent.status}`, { agent: name })}</AlertTitle>
          <AlertDescription className="space-y-1">
            <span className="block">{t("agentChoice.away.body")}</span>
            {isAdmin && (
              <Link
                to="/orgs/$org/organization/private-locations/agents/$uid"
                params={{ org, uid: agent.uid }}
                className="underline"
                data-testid="check-agent-link"
              >
                {t("agentChoice.openAgent")}
              </Link>
            )}
          </AlertDescription>
        </Alert>
      )}
      <AgentWarnings org={org} agentName={name} warnings={warnings} canManageLocations={isAdmin} />
    </>
  );
}
