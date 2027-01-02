import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { AlarmClock, Play } from "lucide-react";
import type { Check } from "@/api/hooks";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { formatSignalTime, heartbeatPhase } from "@/lib/heartbeat-schedule";

/**
 * What a heartbeat waits for: the next signal and the time of its alert, or the
 * run in progress. Nothing while the check is disabled, or before the first
 * signal of a regular interval.
 */
export function HeartbeatStatusCard({ check }: { check: Pick<Check, "heartbeat" | "schedule"> }) {
  const { t, i18n } = useTranslation("checks");
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const interval = setInterval(() => setNow(Date.now()), 5000);
    return () => clearInterval(interval);
  }, []);

  const heartbeat = check.heartbeat;
  const phase = heartbeatPhase(heartbeat, now);
  if (!heartbeat || !phase) return null;

  const timezone = check.schedule?.timezone;
  const time = (iso: string) => formatSignalTime(iso, i18n.language, timezone);
  const facts =
    phase === "running"
      ? [
          { label: t("detail.heartbeat.runningSince"), iso: heartbeat.runStartedAt, testId: "heartbeat-running-since" },
          { label: t("detail.heartbeat.runningUntil"), iso: heartbeat.deadlineAt, testId: "heartbeat-running-until" },
        ]
      : [
          { label: t("detail.heartbeat.expectedAt"), iso: heartbeat.expectedAt, testId: "heartbeat-expected-at" },
          { label: t("detail.heartbeat.alertAt"), iso: heartbeat.deadlineAt, testId: "heartbeat-alert-at" },
        ];
  const Icon = phase === "running" ? Play : AlarmClock;

  return (
    <Card data-testid="heartbeat-status-card" data-phase={phase}>
      <CardContent className="flex flex-wrap items-start gap-x-8 gap-y-3 p-3 sm:p-5">
        {facts.map(
          (fact) =>
            fact.iso && (
              <div key={fact.testId} className="min-w-0">
                <div className="mb-1 flex items-center gap-1.5 text-xs text-muted-foreground sm:text-sm">
                  <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                  {fact.label}
                </div>
                <div className="font-semibold tabular-nums" data-testid={fact.testId}>
                  {time(fact.iso)}
                </div>
              </div>
            ),
        )}
        {phase === "late" && (
          <Badge variant="warning" className="self-center" data-testid="heartbeat-late-badge">
            {t("detail.heartbeat.late")}
          </Badge>
        )}
        {timezone && (
          <p className="w-full text-xs text-muted-foreground" data-testid="heartbeat-timezone">
            {t("detail.heartbeat.timezone", { timezone })}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
