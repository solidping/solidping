import { Info } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { CheckAgent, RegionAgent } from "@/api/hooks";
import { AgentWarnings, type RelayOffer } from "@/components/checks/agent-warnings";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { AgentFinding } from "@/lib/check-agent";

const ANY_AGENT = "any";

/**
 * "Run on": any agent of the private location the check runs in, or one of
 * them (spec 2026-12-28-01). Shown under the regions while that location is
 * the only one; with other regions, says that the choice was dropped.
 */
export function AgentSelect({
  org,
  location,
  agents,
  stored,
  value,
  onChange,
  cleared,
  listing,
  warnings,
  error,
  canManageLocations,
  relay,
}: {
  org: string;
  /** The check's only region when it is a private location, else null. */
  location: string | null;
  /** The active agents of that location. */
  agents: readonly RegionAgent[];
  /** The agent the saved check runs on: may be revoked or deleted since. */
  stored: CheckAgent | undefined;
  /** The chosen agent, "" for any. */
  value: string;
  onChange: (uid: string) => void;
  /** Name of the agent dropped by a change of regions. */
  cleared: string | undefined;
  /** The check lists what runs on its agent. */
  listing: boolean;
  warnings: readonly AgentFinding[];
  error: string | undefined;
  canManageLocations: boolean;
  /** Set when the location can relay the check instead of running it. */
  relay: RelayOffer | undefined;
}) {
  const { t } = useTranslation("checks");

  const clearedNote = cleared !== undefined && (
    <Alert data-testid="check-agent-cleared">
      <Info />
      <AlertDescription>{t("agentChoice.cleared", { agent: cleared })}</AlertDescription>
    </Alert>
  );

  if (!location) return clearedNote || null;

  // The saved agent stays selectable while it is still the choice.
  const gone = stored && value === stored.uid && !agents.some((agent) => agent.uid === stored.uid) ? stored : undefined;
  const chosenName = agents.find((agent) => agent.uid === value)?.name ?? gone?.name ?? "";
  const moved = listing && stored && value !== "" && value !== stored.uid;

  return (
    <div className="space-y-2" data-testid="check-agent-section">
      {clearedNote}
      <Label htmlFor="check-agent">{t("agentChoice.label")}</Label>
      <Select value={value || ANY_AGENT} onValueChange={(next) => onChange(next === ANY_AGENT ? "" : next)}>
        <SelectTrigger
          id="check-agent"
          className="w-full sm:w-80"
          data-testid="check-agent-select"
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? "check-agent-error" : "check-agent-help"}
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ANY_AGENT} data-testid="check-agent-option-any">
            {t("agentChoice.any")}
          </SelectItem>
          {agents.map((agent) => (
            <SelectItem key={agent.uid} value={agent.uid} data-testid={`check-agent-option-${agent.uid}`}>
              {agent.name} ({t(`agentChoice.status.${agent.online ? "online" : "offline"}`)})
            </SelectItem>
          ))}
          {gone && (
            <SelectItem value={gone.uid} data-testid={`check-agent-option-${gone.uid}`}>
              {gone.name || gone.uid.slice(0, 8)} ({t(`agentChoice.status.${gone.status}`)})
            </SelectItem>
          )}
        </SelectContent>
      </Select>
      {error && (
        <p id="check-agent-error" className="text-sm text-destructive" data-testid="check-agent-error">
          {error}
        </p>
      )}
      {value !== "" && (
        <p id="check-agent-help" className="text-xs text-muted-foreground" data-testid="check-agent-help">
          {t("agentChoice.help")}
        </p>
      )}
      <AgentWarnings
        org={org}
        agentName={chosenName}
        warnings={warnings}
        canManageLocations={canManageLocations}
        relay={relay}
      />
      {moved && (
        <Alert data-testid="check-agent-listing-moved">
          <Info />
          <AlertDescription>
            {t("agentChoice.listingMoved", { agent: chosenName, previous: stored.name })}
          </AlertDescription>
        </Alert>
      )}
    </div>
  );
}
