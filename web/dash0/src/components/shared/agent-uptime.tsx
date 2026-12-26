import { useTranslation } from "react-i18next";
import { LiveUptime } from "@/components/shared/relative-time";

/** Why an agent started, as it reports it. */
export type AgentStartReason =
  | "power-on"
  | "restart"
  | "update"
  | "crash"
  | "watchdog"
  | "brownout"
  | "unknown";

/** Starts nobody asked for, shown without hovering. */
const PROBLEMS = new Set<AgentStartReason>(["crash", "watchdog", "brownout"]);

/**
 * How long a connected agent has been running, with its start date and the
 * reason of the start on hover. Nothing for an offline agent, whose uptime is
 * not known any more, nor for one that did not report it.
 */
export function AgentUptime({
  online,
  startedAt,
  startReason,
  "data-testid": testId,
}: {
  online?: boolean;
  startedAt?: string | null;
  startReason?: AgentStartReason | null;
  "data-testid"?: string;
}) {
  const { t } = useTranslation("common");
  if (!online || !startedAt) return null;

  const reason =
    startReason && startReason !== "unknown" ? t(`agentUptime.reasons.${startReason}`) : "";
  const title = [
    t("agentUptime.started", { date: new Date(startedAt).toLocaleString() }),
    reason && t("agentUptime.reason", { reason }),
  ]
    .filter(Boolean)
    .join("\n");

  return (
    <div className="mt-1 text-xs text-muted-foreground" title={title} data-testid={testId}>
      <LiveUptime since={startedAt} />
      {startReason && PROBLEMS.has(startReason) && (
        <span className="text-destructive"> · {reason}</span>
      )}
    </div>
  );
}
