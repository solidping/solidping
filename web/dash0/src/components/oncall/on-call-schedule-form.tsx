import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Save } from "lucide-react";

import {
  useMembers,
  useOnCallSchedules,
  type OnCallHoursRange,
  type OnCallRotationType,
} from "@/api/hooks";
import {
  EmailOnlyBadge,
  useEmailOnlyUserUids,
} from "@/components/notifications/member-coverage";
import { OnCallHoursField } from "@/components/oncall/on-call-hours-field";
import { OnCallWeekPreview } from "@/components/oncall/on-call-week-preview";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { TimezoneCombobox } from "@/components/shared/timezone-combobox";
import { defaultBrowserTimezone } from "@/lib/maintenance-window-timezone";
import { offHoursCandidates } from "@/lib/on-call";

export interface OnCallScheduleFormValues {
  name: string;
  description: string;
  timezone: string;
  rotationType: OnCallRotationType;
  handoffTime: string;
  handoffWeekday: number;
  startAt: string;
  userUids: string[];
  /** null: always on call. */
  activeHours: OnCallHoursRange[] | null;
  offHoursScheduleUid: string | null;
}

interface Props {
  mode: "create" | "edit";
  org: string;
  /** The schedule being edited. */
  scheduleUid?: string;
  initialValues?: Partial<OnCallScheduleFormValues>;
  onSubmit: (values: OnCallScheduleFormValues) => Promise<void> | void;
  onCancel: () => void;
  submitting?: boolean;
  error?: string | null;
}

// Default-from-browser timezone is the v1 simplification — orgs don't carry a
// timezone yet. Falls back to UTC if Intl is unavailable for any reason.
// (Implementation lives in lib/maintenance-window-timezone.ts, shared with the
// one-time maintenance-window form.)

function nextMondayAt9amISO(): string {
  const now = new Date();
  const dayDiff = (8 - now.getDay()) % 7 || 7;
  const mon = new Date(now);
  mon.setDate(now.getDate() + dayDiff);
  mon.setHours(9, 0, 0, 0);
  return mon.toISOString();
}

function buildDefaults(): OnCallScheduleFormValues {
  return {
    name: "",
    description: "",
    timezone: defaultBrowserTimezone(),
    rotationType: "weekly",
    handoffTime: "09:00",
    handoffWeekday: 0,
    startAt: nextMondayAt9amISO(),
    userUids: [],
    activeHours: null,
    offHoursScheduleUid: null,
  };
}

export function OnCallScheduleForm({
  mode,
  org,
  scheduleUid,
  initialValues,
  onSubmit,
  onCancel,
  submitting,
  error,
}: Props) {
  const { t } = useTranslation(["oncall", "common"]);

  const [values, setValues] = useState<OnCallScheduleFormValues>(() => ({
    ...buildDefaults(),
    ...(initialValues ?? {}),
  }));

  const { data: membersResp } = useMembers(org);
  const members = useMemo(() => membersResp?.data ?? [], [membersResp]);
  // Rostering somebody who can only be reached by email is the failure this
  // badge exists to prevent — the silent email fallback in the escalation job
  // makes it look like paging works right up until nobody wakes up.
  const emailOnlyUsers = useEmailOnlyUserUids(org);
  const browserTimezone = useMemo(() => defaultBrowserTimezone(), []);

  const { data: schedules } = useOnCallSchedules(org);
  const candidates = useMemo(
    () => offHoursCandidates(schedules ?? [], scheduleUid),
    [schedules, scheduleUid],
  );
  const names = useMemo(
    () => new Map(members.map((m) => [m.userUid, m.name || m.email])),
    [members],
  );
  // The name does not change the week, so typing it asks nothing.
  const draft = useMemo(
    () => ({
      uid: scheduleUid,
      name: "draft",
      timezone: values.timezone,
      rotationType: values.rotationType,
      handoffTime: values.handoffTime,
      handoffWeekday: values.rotationType === "weekly" ? values.handoffWeekday : undefined,
      startAt: values.startAt,
      userUids: values.userUids,
      activeHours: values.activeHours,
      offHoursScheduleUid: values.offHoursScheduleUid,
    }),
    [
      scheduleUid,
      values.timezone,
      values.rotationType,
      values.handoffTime,
      values.handoffWeekday,
      values.startAt,
      values.userUids,
      values.activeHours,
      values.offHoursScheduleUid,
    ],
  );

  const set = <K extends keyof OnCallScheduleFormValues>(
    key: K,
    next: OnCallScheduleFormValues[K],
  ) => setValues((prev) => ({ ...prev, [key]: next }));

  const toggleUser = (uid: string) => {
    setValues((prev) => ({
      ...prev,
      userUids: prev.userUids.includes(uid)
        ? prev.userUids.filter((u) => u !== uid)
        : [...prev.userUids, uid],
    }));
  };

  const handleSubmit = (event: React.FormEvent) => {
    event.preventDefault();
    void onSubmit({
      ...values,
      // Strip handoffWeekday for daily rotations — the backend rejects it.
      handoffWeekday:
        values.rotationType === "weekly" ? values.handoffWeekday : 0,
    });
  };

  const isEdit = mode === "edit";

  return (
    <form className="space-y-4" onSubmit={handleSubmit}>
      <div className="space-y-2">
        <Label htmlFor="oncall-name">{t("oncall:form.name")}</Label>
        <Input
          id="oncall-name"
          data-testid="oncall-name-input"
          value={values.name}
          onChange={(e) => set("name", e.target.value)}
          placeholder={t("oncall:form.namePlaceholder")}
          required
        />
      </div>

      <div className="space-y-2">
        <Label htmlFor="oncall-desc">{t("oncall:form.description")}</Label>
        <Textarea
          id="oncall-desc"
          value={values.description}
          onChange={(e) => set("description", e.target.value)}
          placeholder={t("oncall:form.descriptionPlaceholder")}
        />
      </div>

      <div className="space-y-2">
        <div className="flex items-center justify-between gap-2">
          <Label htmlFor="oncall-tz">{t("oncall:form.timezone")}</Label>
          {browserTimezone && browserTimezone !== values.timezone && (
            <button
              type="button"
              onClick={() => set("timezone", browserTimezone)}
              className="text-xs text-muted-foreground hover:text-foreground hover:underline"
              data-testid="oncall-timezone-use-browser"
            >
              {t("oncall:form.timezoneUseBrowser", { tz: browserTimezone })}
            </button>
          )}
        </div>
        <TimezoneCombobox
          id="oncall-tz"
          value={values.timezone}
          onChange={(v) => set("timezone", v)}
          placeholder={t("oncall:form.timezonePlaceholder")}
          searchPlaceholder={t("oncall:form.timezoneSearch")}
          emptyLabel={t("oncall:form.noTimezones")}
          testId="oncall-timezone-select"
        />
      </div>

      <div className="grid grid-cols-2 gap-4">
        <div className="space-y-2">
          <Label htmlFor="oncall-rotation-type">{t("oncall:form.rotationType")}</Label>
          <Select
            value={values.rotationType}
            onValueChange={(v) => set("rotationType", v as OnCallRotationType)}
          >
            <SelectTrigger id="oncall-rotation-type">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="daily">{t("oncall:detail.rotationDaily")}</SelectItem>
              <SelectItem value="weekly">{t("oncall:detail.rotationWeekly")}</SelectItem>
            </SelectContent>
          </Select>
        </div>

        <div className="space-y-2">
          <Label htmlFor="oncall-hot">{t("oncall:form.handoffTime")}</Label>
          <Input
            id="oncall-hot"
            value={values.handoffTime}
            onChange={(e) => set("handoffTime", e.target.value)}
            placeholder={t("oncall:form.handoffTimePlaceholder")}
            pattern="[0-2][0-9]:[0-5][0-9]"
            required
          />
        </div>
      </div>

      {values.rotationType === "weekly" && (
        <div className="space-y-2">
          <Label htmlFor="oncall-handoff-weekday">{t("oncall:form.handoffWeekday")}</Label>
          <Select
            value={String(values.handoffWeekday)}
            onValueChange={(v) => set("handoffWeekday", Number(v))}
          >
            <SelectTrigger id="oncall-handoff-weekday">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"] as const).map(
                (day, idx) => (
                  <SelectItem key={day} value={String(idx)}>
                    {t(`oncall:form.weekday${day}`)}
                  </SelectItem>
                ),
              )}
            </SelectContent>
          </Select>
        </div>
      )}

      <div className="space-y-2">
        <Label htmlFor="oncall-start">{t("oncall:form.startAt")}</Label>
        <Input
          id="oncall-start"
          value={values.startAt}
          onChange={(e) => set("startAt", e.target.value)}
          required
        />
        <p className="text-xs text-muted-foreground">
          {t("oncall:form.startAtHelp")}
        </p>
        {isEdit && (
          <p className="text-xs text-amber-600 dark:text-amber-400">
            {t("oncall:form.startAtWarning")}
          </p>
        )}
      </div>

      <div className="space-y-2">
        <Label>{t("oncall:form.userUids")}</Label>
        <p className="text-xs text-muted-foreground">
          {t("oncall:form.userUidsHelp")}
        </p>
        <div className="border rounded p-2 max-h-64 overflow-y-auto">
          {members.length === 0 ? (
            <p className="text-sm text-muted-foreground py-2">
              {t("oncall:detail.noUsers")}
            </p>
          ) : (
            members.map((m) => (
              <label
                key={m.userUid}
                className="flex items-center gap-2 py-1 cursor-pointer"
                data-testid="oncall-member-option"
                data-member-email={m.email}
              >
                <input
                  type="checkbox"
                  checked={values.userUids.includes(m.userUid)}
                  onChange={() => toggleUser(m.userUid)}
                />
                <span className="flex flex-wrap items-center gap-2 text-sm">
                  <span>
                    {m.name || m.email}
                    {m.name ? (
                      <span className="text-muted-foreground"> ({m.email})</span>
                    ) : null}
                  </span>
                  {emailOnlyUsers.has(m.userUid) && <EmailOnlyBadge />}
                </span>
              </label>
            ))
          )}
        </div>
      </div>

      <OnCallHoursField
        value={{
          activeHours: values.activeHours,
          offHoursScheduleUid: values.offHoursScheduleUid,
        }}
        onChange={(next) => setValues((prev) => ({ ...prev, ...next }))}
        candidates={candidates}
      />

      <OnCallWeekPreview org={org} draft={draft} names={names} />

      {error && (
        <p className="text-sm text-destructive" role="alert">
          {error}
        </p>
      )}

      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" onClick={onCancel}>
          {t("oncall:form.cancel")}
        </Button>
        <Button
          type="submit"
          disabled={submitting || values.activeHours?.some((range) => range.days.length === 0)}
          data-testid="oncall-form-submit"
          aria-label={t("oncall:form.submit")}
        >
          <Save />
          <span className="hidden sm:inline">{t("oncall:form.submit")}</span>
        </Button>
      </div>
    </form>
  );
}
