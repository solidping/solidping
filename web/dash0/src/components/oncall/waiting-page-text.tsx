import { useTranslation } from "react-i18next";

import type { Event } from "@/api/hooks";
import { formatWhen } from "@/lib/on-call";

// WaitingPageText words an incident.escalation_waiting event: "Bureau: nobody on
// call, the page waits until Monday 09:00", in the timezone of the schedule.
export function WaitingPageText({ event }: { event: Event }) {
  const { t, i18n } = useTranslation(["events"]);
  const text = (key: string) => {
    const value = event.payload?.[key];
    return typeof value === "string" ? value : "";
  };
  const until = text("waits_until");
  if (Number.isNaN(Date.parse(until))) return null;

  return (
    <span data-testid="event-detail-waiting">
      {t("events:descriptions.escalation_waiting", {
        schedule: text("schedule_name"),
        when: formatWhen(
          until,
          text("timezone") || "UTC",
          i18n.language,
          event.createdAt ? Date.parse(event.createdAt) : undefined,
        ),
      })}
    </span>
  );
}
