import { AlertTriangle } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { agentWarningKey, type AgentFinding } from "@/lib/check-agent";

/** Going through the location of the agent instead of running on it. */
export interface RelayOffer {
  /** The location, as shown. */
  location: string;
  isPending: boolean;
  onUse: () => void;
}

/**
 * What the server says about the agent a check runs on (spec 2026-12-28-01):
 * in the UI language, with the way to fix it. Never blocks a save.
 */
export function AgentWarnings({
  org,
  agentName,
  warnings,
  canManageLocations,
  relay,
}: {
  org: string;
  agentName: string;
  warnings: readonly AgentFinding[];
  /** The private locations page is for the org's admins. */
  canManageLocations: boolean;
  /** Set when the location relays this check type: the way out of `cannotRun`. */
  relay?: RelayOffer;
}) {
  const { t } = useTranslation("checks");

  return warnings.map((warning) => {
    const key = agentWarningKey(warning.code);
    const relayed = key === "cannotRun" ? relay : undefined;

    return (
      <Alert
        key={warning.code ?? warning.message}
        variant="warning"
        data-testid={`check-agent-warning-${key ?? "other"}`}
      >
        <AlertTriangle />
        <AlertDescription className="space-y-2">
          <span className="block">
            {relayed
              ? t("agentChoice.warnings.cannotRunRelay", { agent: agentName, location: relayed.location })
              : key
                ? t(`agentChoice.warnings.${key}`, { agent: agentName })
                : warning.message}
          </span>
          {key === "notMonitored" && canManageLocations && (
            <Link
              to="/orgs/$org/organization/private-locations"
              params={{ org }}
              className="underline"
              data-testid="check-agent-restore-monitor-link"
            >
              {t("agentChoice.restoreMonitor")}
            </Link>
          )}
          {relayed && (
            <Button
              type="button"
              size="sm"
              className="h-auto min-h-9 whitespace-normal"
              disabled={relayed.isPending}
              onClick={relayed.onUse}
              data-testid="check-agent-use-relay"
            >
              {t("tunnel.location.useAsRelay", { location: relayed.location })}
            </Button>
          )}
        </AlertDescription>
      </Alert>
    );
  });
}
