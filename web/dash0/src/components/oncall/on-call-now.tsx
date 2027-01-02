import { useTranslation } from "react-i18next";

import type { OnCallSchedule } from "@/api/hooks";
import { formatWhen } from "@/lib/on-call";

// useOnCallNow words who is on call on a schedule right now: "Dave", "Dave, via
// Nights and weekends", "Nobody, resumes Monday 09:00" or "No one on call".
export function useOnCallNow() {
  const { t, i18n } = useTranslation(["oncall"]);

  return (schedule: OnCallSchedule, all: OnCallSchedule[] = []): string => {
    const person = schedule.currentlyOnCall;
    if (person) {
      const name = person.name || person.email;
      const via =
        person.scheduleUid && person.scheduleUid !== schedule.uid
          ? all.find((s) => s.uid === person.scheduleUid)
          : undefined;
      return via ? t("oncall:list.via", { name, schedule: via.name }) : name;
    }
    if (schedule.nextActiveAt) {
      return t("oncall:list.nobodyUntil", {
        when: formatWhen(schedule.nextActiveAt, schedule.timezone, i18n.language),
      });
    }
    return t("oncall:list.noOneOnCall");
  };
}
