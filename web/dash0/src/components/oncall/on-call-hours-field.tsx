import { useTranslation } from "react-i18next";
import { Plus, Trash2 } from "lucide-react";

import type { OnCallHoursRange, OnCallSchedule } from "@/api/hooks";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { SegmentedControl } from "@/components/ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { weekdayName } from "@/lib/on-call";
import { cn } from "@/lib/utils";

const OFFICE_HOURS: OnCallHoursRange = { days: [0, 1, 2, 3, 4], from: "09:00", to: "18:00" };
// A Radix select item cannot have an empty value.
const NOBODY = "nobody";

export interface OnCallHoursValue {
  /** null: always on call. */
  activeHours: OnCallHoursRange[] | null;
  offHoursScheduleUid: string | null;
}

interface Props {
  value: OnCallHoursValue;
  onChange: (next: OnCallHoursValue) => void;
  /** The schedules that can take over: the ones that would loop are left out. */
  candidates: OnCallSchedule[];
}

// OnCallHoursField picks when somebody is on call, and who takes over outside
// these hours.
export function OnCallHoursField({ value, onChange, candidates }: Props) {
  const { t, i18n } = useTranslation(["oncall"]);
  const ranges = value.activeHours;

  const setRange = (index: number, patch: Partial<OnCallHoursRange>) =>
    onChange({
      ...value,
      activeHours: (ranges ?? []).map((range, i) =>
        i === index ? { ...range, ...patch } : range,
      ),
    });

  const toggleDay = (index: number, range: OnCallHoursRange, day: number) =>
    setRange(index, {
      days: range.days.includes(day)
        ? range.days.filter((d) => d !== day)
        : [...range.days, day].sort((a, b) => a - b),
    });

  return (
    <fieldset className="space-y-3" data-testid="oncall-hours">
      <legend className="text-sm font-medium">{t("oncall:form.hours")}</legend>
      <SegmentedControl
        value={ranges ? "certain" : "always"}
        onValueChange={(mode) =>
          onChange(
            mode === "always"
              ? { activeHours: null, offHoursScheduleUid: null }
              : { ...value, activeHours: ranges ?? [OFFICE_HOURS] },
          )
        }
        options={[
          { value: "always", label: t("oncall:form.hoursAlways"), testId: "oncall-hours-always" },
          { value: "certain", label: t("oncall:form.hoursCertain"), testId: "oncall-hours-certain" },
        ]}
        aria-label={t("oncall:form.hours")}
      />

      {ranges && (
        <>
          {ranges.map((range, index) => (
            <div
              key={index}
              className="space-y-3 rounded-md border p-3"
              data-testid="oncall-hours-range"
            >
              <div className="grid grid-cols-7 gap-1">
                {[0, 1, 2, 3, 4, 5, 6].map((day) => {
                  const on = range.days.includes(day);
                  return (
                    <Button
                      key={day}
                      type="button"
                      variant={on ? "default" : "outline"}
                      className={cn("h-10 min-w-0 px-0 text-xs sm:text-sm")}
                      aria-pressed={on}
                      aria-label={weekdayName(day, i18n.language, "long")}
                      data-testid={`oncall-hours-${index}-day-${day}`}
                      onClick={() => toggleDay(index, range, day)}
                    >
                      {weekdayName(day, i18n.language)}
                    </Button>
                  );
                })}
              </div>
              {range.days.length === 0 && (
                <p className="text-xs text-destructive" role="alert">
                  {t("oncall:form.hoursNoDay")}
                </p>
              )}
              <div className="flex items-end gap-2">
                <div className="min-w-0 flex-1 space-y-1">
                  <Label htmlFor={`oncall-hours-${index}-from`}>
                    {t("oncall:form.hoursFrom")}
                  </Label>
                  <Input
                    id={`oncall-hours-${index}-from`}
                    data-testid={`oncall-hours-${index}-from`}
                    type="time"
                    required
                    value={range.from}
                    onChange={(e) => setRange(index, { from: e.target.value })}
                  />
                </div>
                <div className="min-w-0 flex-1 space-y-1">
                  <Label htmlFor={`oncall-hours-${index}-to`}>{t("oncall:form.hoursTo")}</Label>
                  <Input
                    id={`oncall-hours-${index}-to`}
                    data-testid={`oncall-hours-${index}-to`}
                    type="time"
                    required
                    value={range.to}
                    onChange={(e) => setRange(index, { to: e.target.value })}
                  />
                </div>
                {ranges.length > 1 && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label={t("oncall:form.hoursRemove")}
                    data-testid={`oncall-hours-${index}-remove`}
                    onClick={() =>
                      onChange({ ...value, activeHours: ranges.filter((_, i) => i !== index) })
                    }
                  >
                    <Trash2 />
                  </Button>
                )}
              </div>
            </div>
          ))}
          <p className="text-xs text-muted-foreground">{t("oncall:form.hoursHelp")}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="oncall-hours-add"
            onClick={() =>
              onChange({
                ...value,
                activeHours: [...ranges, { days: [5, 6], from: "09:00", to: "18:00" }],
              })
            }
          >
            <Plus />
            {t("oncall:form.hoursAdd")}
          </Button>

          <div className="space-y-2">
            <Label htmlFor="oncall-off-hours">{t("oncall:form.offHours")}</Label>
            <Select
              value={value.offHoursScheduleUid ?? NOBODY}
              onValueChange={(uid) =>
                onChange({ ...value, offHoursScheduleUid: uid === NOBODY ? null : uid })
              }
            >
              <SelectTrigger id="oncall-off-hours" data-testid="oncall-off-hours">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={NOBODY} data-testid="oncall-off-hours-nobody">
                  {t("oncall:form.offHoursNobody")}
                </SelectItem>
                {candidates.map((schedule) => (
                  <SelectItem
                    key={schedule.uid}
                    value={schedule.uid}
                    data-testid="oncall-off-hours-option"
                    data-uid={schedule.uid}
                  >
                    {schedule.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {!value.offHoursScheduleUid && (
              <p className="text-xs text-muted-foreground">
                {t("oncall:form.offHoursNobodyHelp")}
              </p>
            )}
          </div>
        </>
      )}
    </fieldset>
  );
}
