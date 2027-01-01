import { useTranslation } from "react-i18next";
import type { Check } from "@/api/hooks";
import { formatDurationCoarse } from "@/components/shared/relative-time";
import { parsePeriodMs } from "@/lib/check-detail-format";

/** When a check runs or is expected: its cron and timezone, or "Every 10s",
 * never the raw HH:MM:SS of the API. */
export function CheckExpectation({ check }: { check: Pick<Check, "period" | "schedule"> }) {
  const { t } = useTranslation("checks");
  if (check.schedule) {
    return (
      <span data-testid="check-schedule">
        <span className="font-mono">{check.schedule.cron}</span> ({check.schedule.timezone})
      </span>
    );
  }
  const periodMs = parsePeriodMs(check.period);
  return <>{periodMs != null ? t("detail.every", { period: formatDurationCoarse(periodMs) }) : check.period}</>;
}
