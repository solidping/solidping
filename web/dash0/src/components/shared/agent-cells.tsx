import { useTranslation } from "react-i18next";
import type { AgentInfo, SystemWorker } from "@/api/hooks";
import { Badge } from "@/components/ui/badge";
import { AgentSystemCell } from "@/components/shared/agent-system";
import { AgentUptime } from "@/components/shared/agent-uptime";
import { AgentVersionCell, followsServerVersion } from "@/components/shared/agent-version";
import { LiveDurationAgo } from "@/components/shared/relative-time";
import { formatDuration } from "@/lib/period-estimate";

/**
 * The version, system and presence cells of an agent, the same on every page
 * that lists agents: the organization's private locations and the server's
 * workers. `idPrefix` only names the test ids (`<prefix>-version-<uid>`).
 */
interface AgentCellProps {
  agent: AgentInfo | SystemWorker;
  idPrefix: "agent" | "worker";
}

/**
 * What the agent runs and whether it is out of date. Another program than
 * SolidPing (the ESP32 firmware) is named, and has nothing to compare its
 * version with.
 */
export function AgentVersion({
  agent,
  idPrefix,
  serverVersion,
}: AgentCellProps & { serverVersion?: string | null }) {
  const follows = followsServerVersion(agent);

  return (
    <>
      {!follows && (
        <div
          className="text-xs text-muted-foreground"
          data-testid={`${idPrefix}-software-${agent.uid}`}
        >
          {agent.description?.software}
        </div>
      )}
      <AgentVersionCell
        agentVersion={agent.version}
        serverVersion={follows ? serverVersion : agent.version}
        pinned={agent.versionPinned}
        selfUpdated={agent.selfUpdated}
        imageVersion={agent.imageVersion}
        runtime={agent.runtime}
        upgradeIgnored={agent.upgradeIgnored}
        supported={agent.versionSupported !== false}
        outdated={agent.outdated}
        minVersion={agent.minVersion}
        data-testid={`${idPrefix}-version-${agent.uid}`}
      />
    </>
  );
}

/** The device the agent is, when it is one, and the system it runs on. */
export function AgentSystem({ agent, idPrefix }: AgentCellProps) {
  const device = agent.description?.device;

  return (
    <>
      {device && (
        <div className="text-xs" data-testid={`${idPrefix}-device-${agent.uid}`}>
          {device}
        </div>
      )}
      {(agent.system || !device) && (
        <AgentSystemCell
          system={agent.system}
          data-testid={`${idPrefix}-system-${agent.uid}`}
        />
      )}
    </>
  );
}

/**
 * Whether the agent is connected, when it was last seen and for how long it has
 * been running. A revoked or deleted agent is neither online nor offline.
 */
export function AgentPresence({ agent, idPrefix }: AgentCellProps) {
  const { t } = useTranslation("org");
  const { uid, online, lastSeenAt, maxIdleSeconds, offlineAfterSeconds } = agent;
  const status = "status" in agent ? agent.status : "active";

  return (
    <div className="text-sm text-muted-foreground">
      <div className="flex flex-wrap items-center gap-2">
        {status === "active" && (
          <Badge
            variant={online ? "success" : "destructive"}
            data-testid={`${idPrefix}-online-${uid}`}
            data-online={online ? "true" : "false"}
          >
            {online ? t("privateLocations.agents.online") : t("privateLocations.agents.offline")}
          </Badge>
        )}
        <span data-testid={`${idPrefix}-last-seen-${uid}`}>
          {lastSeenAt ? (
            <span title={new Date(lastSeenAt).toLocaleString()}>
              <LiveDurationAgo since={lastSeenAt} />
            </span>
          ) : (
            t("privateLocations.agents.never")
          )}
        </span>
      </div>
      <AgentUptime
        online={online}
        startedAt={agent.startedAt}
        startReason={agent.startReason}
        data-testid={`${idPrefix}-uptime-${uid}`}
      />
      {maxIdleSeconds ? (
        <div
          className="mt-1 text-xs"
          data-testid={`${idPrefix}-idle-window-${uid}`}
          title={t("privateLocations.agents.idleWindowHint", {
            window: formatDuration(maxIdleSeconds),
          })}
        >
          {t("privateLocations.agents.idleWindow", {
            window: formatDuration(maxIdleSeconds),
            offline: formatDuration(offlineAfterSeconds ?? 5 * maxIdleSeconds),
          })}
        </div>
      ) : null}
    </div>
  );
}
