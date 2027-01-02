import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import { useOnCallDraftPreview, type PreviewOnCallDraftRequest } from "@/api/hooks";
import { OnCallCalendar } from "@/components/oncall/on-call-calendar";
import { utcToZonedInput, zonedInputToUtc } from "@/lib/maintenance-window-timezone";
import { hoursWithoutAnybody } from "@/lib/on-call";

interface Props {
  org: string;
  draft: PreviewOnCallDraftRequest;
  names: Map<string, string>;
}

// The midnight that starts the week: today, or the day the rotation starts.
function weekStart(draft: PreviewOnCallDraftRequest): string | null {
  const start = Date.parse(draft.startAt);
  if (Number.isNaN(start)) return null;
  const first = new Date(Math.max(start, Date.now())).toISOString();
  const day = utcToZonedInput(first, draft.timezone);
  return day && zonedInputToUtc(day.date, "00:00", draft.timezone);
}

// OnCallWeekPreview shows the week of a schedule that is not saved yet. The
// server computes it: the rules are not copied here.
export function OnCallWeekPreview({ org, draft, names }: Props) {
  const { t } = useTranslation(["oncall"]);
  const from = useMemo(() => weekStart(draft), [draft]);
  const ready = from !== null && draft.userUids.length > 0;
  const { data: slots, isError } = useOnCallDraftPreview(org, ready ? draft : null, from ?? "", 7);

  const nobody = hoursWithoutAnybody(slots ?? []);

  return (
    <div className="space-y-3 rounded-md border p-3" data-testid="oncall-week-preview">
      <p className="text-sm font-medium">{t("oncall:form.week")}</p>
      {draft.userUids.length === 0 ? (
        <p className="text-sm text-muted-foreground">{t("oncall:form.weekNoMembers")}</p>
      ) : isError || !from ? (
        <p className="text-sm text-muted-foreground" role="status">
          {t("oncall:form.weekUnavailable")}
        </p>
      ) : slots && slots.length > 0 ? (
        <>
          <OnCallCalendar slots={slots} timezone={draft.timezone} names={names} />
          <p className="text-sm text-muted-foreground" data-testid="oncall-week-summary">
            {nobody > 0
              ? t("oncall:form.weekNobody", { hours: nobody })
              : t("oncall:form.weekCovered")}
          </p>
        </>
      ) : null}
    </div>
  );
}
