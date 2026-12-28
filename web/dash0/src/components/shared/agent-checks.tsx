import { useId, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  useAgents,
  useChecks,
  useKeepChecksOnAgent,
  useMoveAgentChecks,
  type AgentCheckRef,
  type AgentInfo,
  type PrivateRegion,
} from "@/api/hooks";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

// The checks that only run on one agent, seen from the private locations
// pages (spec 2026-12-28-01).

const ANY_AGENT = "any";

/** The most checks one page of the API returns. */
const MAX_LISTED_CHECKS = 100;

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function CheckLinks({ org, checks, testId }: { org: string; checks: readonly AgentCheckRef[]; testId: string }) {
  return (
    <ul className="max-h-48 list-disc space-y-1 overflow-y-auto pl-5 text-sm" data-testid={testId}>
      {checks.map((check) => (
        <li key={check.uid}>
          <Link
            to="/orgs/$org/checks/$checkUid"
            params={{ org, checkUid: check.uid }}
            search={{ graphPeriod: undefined, graphFull: undefined, region: undefined }}
            className="break-words text-primary underline-offset-4 hover:underline"
            data-testid={`${testId}-link-${check.slug ?? check.uid}`}
          >
            {check.name || check.slug || check.uid}
          </Link>
        </li>
      ))}
    </ul>
  );
}

function AgentPicker({
  label,
  value,
  onChange,
  agents,
  withAny,
  testId,
}: {
  label: string;
  value: string;
  onChange: (uid: string) => void;
  agents: readonly AgentInfo[];
  withAny?: boolean;
  testId: string;
}) {
  const { t } = useTranslation("checks");
  const id = useId();

  return (
    <div className="min-w-0 flex-1 space-y-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger id={id} className="w-full" data-testid={testId}>
          <SelectValue placeholder={t("agentChoice.choose")} />
        </SelectTrigger>
        <SelectContent>
          {agents.map((agent) => (
            <SelectItem key={agent.uid} value={agent.uid} data-testid={`${testId}-option-${agent.uid}`}>
              {agent.name} ({t(`agentChoice.status.${agent.online ? "online" : "offline"}`)})
            </SelectItem>
          ))}
          {withAny && (
            <SelectItem value={ANY_AGENT} data-testid={`${testId}-option-any`}>
              {t("agentChoice.any")}
            </SelectItem>
          )}
        </SelectContent>
      </Select>
    </div>
  );
}

/**
 * Moves every check that only runs on an agent, whatever became of it, to
 * another one of its location or to any agent, and says which ones cannot run
 * there yet.
 */
export function MoveAgentChecks({ org, agent }: { org: string; agent: AgentInfo }) {
  const { t } = useTranslation("checks");
  const { data: agents } = useAgents(org);
  const move = useMoveAgentChecks(org);
  const [target, setTarget] = useState("");
  const count = agent.dedicatedChecks ?? 0;
  const targets = (agents ?? []).filter(
    (row) => row.uid !== agent.uid && row.region === agent.region && row.status === "active",
  );
  const unreadable = move.data?.cannotReadSecrets ?? [];

  const onMove = async () => {
    try {
      const moved = await move.mutateAsync({ uid: agent.uid, toAgentUid: target === ANY_AGENT ? null : target });
      toast.success(t("agentChoice.move.done", { count: moved.count }));
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  return (
    <div className="space-y-3">
      {count > 0 && (
        <div className="flex flex-col gap-2 sm:flex-row sm:items-end" data-testid="move-agent-checks">
          <AgentPicker
            label={t("agentChoice.move.label")}
            value={target}
            onChange={setTarget}
            agents={targets}
            withAny
            testId="move-agent-checks-target"
          />
          <Button
            type="button"
            variant="outline"
            onClick={() => void onMove()}
            disabled={!target || move.isPending}
            data-testid="move-agent-checks-button"
          >
            {move.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("agentChoice.move.button", { count })}
          </Button>
        </div>
      )}
      {unreadable.length > 0 && (
        <Alert variant="warning" data-testid="move-agent-checks-unreadable">
          <AlertDescription className="space-y-2">
            <span className="block">{t("agentChoice.move.unreadable")}</span>
            <CheckLinks org={org} checks={unreadable} testId="move-agent-checks-unreadable-list" />
          </AlertDescription>
        </Alert>
      )}
    </div>
  );
}

/** On an agent's page: the checks that only run on it, and the way to move them. */
export function AgentChecksCard({ org, agent }: { org: string; agent: AgentInfo }) {
  const { t } = useTranslation(["checks", "dashboard"]);
  const { data: checks } = useChecks(org, { agentUid: agent.uid, limit: MAX_LISTED_CHECKS });
  const count = agent.dedicatedChecks ?? 0;

  return (
    <Card className="max-w-2xl" data-testid="agent-checks-card">
      <CardHeader>
        <CardTitle>{t("agentChoice.dedicated.title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <p className="text-sm text-muted-foreground" data-testid="agent-checks-count">
          {count > 0 ? t("agentChoice.dedicated.count", { count }) : t("agentChoice.dedicated.none")}
        </p>
        {count > 0 && <CheckLinks org={org} checks={checks ?? []} testId="agent-checks-list" />}
        {checks?.length === MAX_LISTED_CHECKS && count > checks.length && (
          <p className="text-xs text-muted-foreground" data-testid="agent-checks-shown">
            {t("dashboard:recentFailures.shown", { shown: checks.length, total: count })}
          </p>
        )}
        <MoveAgentChecks org={org} agent={agent} />
      </CardContent>
    </Card>
  );
}

/** Whether to offer to keep local checks on the location's only agent, before
 * a second one joins and takes some of them. */
export function offersToKeepChecks(region: PrivateRegion): boolean {
  return region.agentCount === 1 && (region.localChecks?.length ?? 0) > 0;
}

/**
 * Lists the checks of a location that look at the agent's own machine while
 * any agent may run them, with one button to keep them on an agent. Offered,
 * never automatic.
 */
export function KeepChecksOffer({ org, region }: { org: string; region: PrivateRegion }) {
  const { t } = useTranslation("checks");
  const { data: allAgents } = useAgents(org);
  const keep = useKeepChecksOnAgent(org);
  const [picked, setPicked] = useState("");
  const checks = region.localChecks ?? [];
  const agents = (allAgents ?? []).filter((row) => row.region === region.region && row.status === "active");
  const agent = agents.length === 1 ? agents[0] : agents.find((row) => row.uid === picked);

  if (checks.length === 0 || agents.length === 0) return null;

  const onKeep = async () => {
    if (!agent) return;
    try {
      const skipped = await keep.mutateAsync({ checkUids: checks.map((check) => check.uid), agentUid: agent.uid });
      if (skipped.length > 0) toast.error(t("agentChoice.keep.skipped", { count: skipped.length }));
      else toast.success(t("agentChoice.keep.done", { agent: agent.name }));
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  return (
    <Alert variant="warning" data-testid={`keep-checks-offer-${region.slug}`}>
      <AlertTitle>{t("agentChoice.keep.title", { location: region.name })}</AlertTitle>
      <AlertDescription className="w-full space-y-3">
        <span className="block">
          {agents.length === 1 ? t("agentChoice.keep.beforeSecond") : t("agentChoice.keep.several")}
        </span>
        <CheckLinks org={org} checks={checks} testId="keep-checks-list" />
        <div className="flex w-full flex-col gap-2 sm:flex-row sm:items-end">
          {agents.length > 1 && (
            <AgentPicker
              label={t("agentChoice.label")}
              value={picked}
              onChange={setPicked}
              agents={agents}
              testId="keep-checks-agent"
            />
          )}
          <Button
            type="button"
            className="h-auto min-h-9 whitespace-normal"
            onClick={() => void onKeep()}
            disabled={!agent || keep.isPending}
            data-testid="keep-checks-button"
          >
            {keep.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {agent
              ? t("agentChoice.keep.button", { count: checks.length, agent: agent.name })
              : t("agentChoice.keep.buttonNoAgent", { count: checks.length })}
          </Button>
        </div>
      </AlertDescription>
    </Alert>
  );
}
