import { useTranslation } from "react-i18next";
import { AlertTriangle } from "lucide-react";

import type { AgentInfo } from "@/api/hooks";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";

/**
 * Two live processes use the keys of one agent, e.g. a copied data volume
 * (spec 2026-12-30-01). The server says so in `identitySharedSince` and clears
 * it once one of the two is gone.
 */
export function AgentSharedIdentityBadge({ agent }: { agent: AgentInfo }) {
  const { t } = useTranslation(["org"]);
  if (!agent.identitySharedSince) return null;

  return (
    <Badge variant="warning" className="gap-1" data-testid={`agent-shared-identity-badge-${agent.uid}`}>
      <AlertTriangle className="h-3 w-3" />
      {t("privateLocations.sharedIdentity.title")}
    </Badge>
  );
}

/** The same on the agent's page, with what to do about it. */
export function AgentSharedIdentityAlert({ agent }: { agent: AgentInfo }) {
  const { t } = useTranslation(["org"]);
  if (!agent.identitySharedSince) return null;

  return (
    <Alert variant="warning" data-testid="agent-shared-identity-alert">
      <AlertTitle>{t("privateLocations.sharedIdentity.title")}</AlertTitle>
      <AlertDescription className="space-y-2">
        <p>{t("privateLocations.sharedIdentity.body")}</p>
        <a
          href="https://docs.solidping.io/features/private-locations#shared-identity"
          target="_blank"
          rel="noopener"
          className="inline-block font-medium underline underline-offset-4"
          data-testid="agent-shared-identity-docs-link"
        >
          {t("privateLocations.sharedIdentity.docs")}
        </a>
      </AlertDescription>
    </Alert>
  );
}
