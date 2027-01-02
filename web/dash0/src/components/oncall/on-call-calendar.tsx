import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { OnCallPreviewSlot } from "@/api/hooks";
import {
  calendarDays,
  calendarPeople,
  DAY_MINUTES,
  formatMinute,
  type CalendarSegment,
} from "@/lib/on-call";
import { cn } from "@/lib/utils";

// Categorical, per-participant palette, kept as raw Tailwind hues on purpose
// (spec 2026-09-24-01 §4). These are identities, not the product blue, and the
// calendar renders text-white on them: --primary would not work here, because in
// dark mode it is a LIGHT blue white text can't sit on.
const COLOR_PALETTE = [
  "bg-blue-600",
  "bg-emerald-700",
  "bg-amber-700",
  "bg-rose-600",
  "bg-violet-600",
  "bg-cyan-700",
  "bg-orange-700",
  "bg-pink-600",
];

const HATCHED = {
  backgroundImage:
    "repeating-linear-gradient(45deg, var(--border) 0 4px, transparent 4px 8px)",
};

// A narrower piece has no room for a name: its row reads it to a screen reader
// and the tooltip shows it.
const MIN_LABEL_MINUTES = 150;

interface OnCallCalendarProps {
  slots: OnCallPreviewSlot[];
  timezone: string;
  /** Names by user UID. */
  names: Map<string, string>;
  testId?: string;
}

// OnCallCalendar shows who is on call, one row per day from 0 to 24 h in the
// timezone of the schedule. Hours without anybody are hatched and named.
export function OnCallCalendar({
  slots,
  timezone,
  names,
  testId = "oncall-calendar",
}: OnCallCalendarProps) {
  const { t, i18n } = useTranslation(["oncall"]);
  const days = useMemo(() => calendarDays(slots, timezone), [slots, timezone]);
  const people = useMemo(() => calendarPeople(slots), [slots]);
  const hasNobody = slots.some((slot) => slot.userUid === null);

  const nameOf = (segment: CalendarSegment) => {
    if (segment.userUid === null) return t("oncall:detail.nobody");
    const name = names.get(segment.userUid) ?? segment.userUid;
    return segment.overrideUid ? t("oncall:detail.override", { name }) : name;
  };

  const dayLabel = (date: string) =>
    new Date(`${date}T00:00:00Z`).toLocaleDateString(i18n.language, {
      weekday: "short",
      day: "numeric",
      month: "numeric",
      timeZone: "UTC",
    });

  return (
    <div className="space-y-3" data-testid={testId}>
      <div className="flex items-end gap-2 text-[11px] text-muted-foreground" aria-hidden>
        <span className="w-16 shrink-0 sm:w-20" />
        <div className="relative h-4 flex-1">
          {[0, 6, 12, 18, 24].map((hour) => (
            <span
              key={hour}
              className={cn(
                "absolute",
                hour === 24 ? "right-0" : hour > 0 && "-translate-x-1/2",
              )}
              style={hour === 24 ? undefined : { left: `${(hour / 24) * 100}%` }}
            >
              {hour}
            </span>
          ))}
        </div>
      </div>

      <ol className="space-y-1" aria-label={t("oncall:detail.calendarLabel")}>
        {days.map((day) => (
          <li
            key={day.date}
            className="flex items-center gap-2"
            data-testid="oncall-calendar-day"
            data-date={day.date}
          >
            <span className="w-16 shrink-0 text-xs tabular-nums text-muted-foreground sm:w-20">
              {dayLabel(day.date)}
            </span>
            <div className="relative h-7 flex-1 overflow-hidden rounded border bg-muted/40">
              {day.segments.map((segment) => {
                const name = nameOf(segment);
                const range = `${formatMinute(segment.startMinute)} - ${formatMinute(segment.endMinute)}`;
                const minutes = segment.endMinute - segment.startMinute;
                const nobody = segment.userUid === null;
                return (
                  <div
                    key={segment.startMinute}
                    className={cn(
                      "absolute inset-y-0 flex items-center justify-center overflow-hidden border-r border-background px-1 text-xs last:border-r-0",
                      nobody
                        ? "text-foreground"
                        : cn(
                            "text-white",
                            COLOR_PALETTE[
                              people.indexOf(segment.userUid!) % COLOR_PALETTE.length
                            ],
                          ),
                    )}
                    style={{
                      left: `${(segment.startMinute / DAY_MINUTES) * 100}%`,
                      width: `${(minutes / DAY_MINUTES) * 100}%`,
                      ...(nobody ? HATCHED : {}),
                    }}
                    title={`${range} ${name}`}
                    data-testid="oncall-calendar-segment"
                    data-user-uid={segment.userUid ?? ""}
                    data-start={formatMinute(segment.startMinute)}
                    data-end={formatMinute(segment.endMinute)}
                  >
                    <span className="sr-only">{`${range} ${name}`}</span>
                    {minutes >= MIN_LABEL_MINUTES && (
                      <span
                        aria-hidden
                        className={cn("truncate", nobody && "rounded bg-background/80 px-1")}
                      >
                        {name}
                      </span>
                    )}
                  </div>
                );
              })}
            </div>
          </li>
        ))}
      </ol>

      <div className="flex flex-wrap gap-3 text-xs" data-testid="oncall-calendar-legend">
        {people.map((uid, idx) => (
          <div key={uid} className="flex items-center gap-1">
            <span
              className={cn("inline-block h-3 w-3 rounded", COLOR_PALETTE[idx % COLOR_PALETTE.length])}
            />
            <span>{names.get(uid) ?? uid}</span>
          </div>
        ))}
        {hasNobody && (
          <div className="flex items-center gap-1">
            <span className="inline-block h-3 w-3 rounded border" style={HATCHED} />
            <span>{t("oncall:detail.nobody")}</span>
          </div>
        )}
        <span className="text-muted-foreground">{timezone}</span>
      </div>
    </div>
  );
}
