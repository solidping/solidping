import { useEffect, type Dispatch, type ReactNode, type SetStateAction } from "react";
import { useTranslation } from "react-i18next";
import { Loader2 } from "lucide-react";
import { ApiError } from "@/api/client";
import { useSchedulePreview } from "@/api/hooks";
import { TimezoneCombobox } from "@/components/shared/timezone-combobox";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { SegmentedControl } from "@/components/ui/segmented-control";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  AMOUNT_UNITS,
  CRON_PRESETS,
  amountError,
  amountOf,
  amountSeconds,
  formatSignalTime,
  proposedGraceSeconds,
  switchHeartbeatMode,
  type Amount,
  type AmountUnit,
  type HeartbeatFormState,
} from "@/lib/heartbeat-schedule";
import { useDebounce } from "@/lib/use-debounce";

const unitLabels: Record<AmountUnit, string> = {
  seconds: "form.unitSeconds",
  minutes: "form.unitMinutes",
  hours: "form.unitHours",
  days: "form.unitDays",
};

/** A duration that can be empty: a number and its unit. */
function AmountField({
  id,
  label,
  help,
  error,
  amount,
  onChange,
}: {
  id: string;
  label: string;
  help: string;
  error?: string;
  amount: Amount;
  onChange: (amount: Amount) => void;
}) {
  const { t } = useTranslation("checks");
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label}</Label>
      <div className="flex gap-2">
        <Input
          id={id}
          type="number"
          min={0}
          inputMode="numeric"
          className="w-24"
          placeholder={t("form.heartbeat.none")}
          value={amount.value}
          onChange={(e) => onChange({ ...amount, value: e.target.value })}
          aria-invalid={error ? true : undefined}
          aria-describedby={`${id}-help`}
          data-testid={`${id}-input`}
        />
        <Select value={amount.unit} onValueChange={(unit) => onChange({ ...amount, unit: unit as AmountUnit })}>
          <SelectTrigger className="flex-1" aria-label={label} data-testid={`${id}-unit-select`}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {AMOUNT_UNITS.map((unit) => (
              <SelectItem key={unit} value={unit}>
                {t(unitLabels[unit])}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      {error && (
        <p className="text-sm text-destructive" role="alert" data-testid={`${id}-error`}>
          {error}
        </p>
      )}
      <p id={`${id}-help`} className="text-xs text-muted-foreground">
        {help}
      </p>
    </div>
  );
}

/**
 * When a heartbeat is expected: at a regular interval (the field of the form,
 * passed as children) or at the times of a cron expression, with its next
 * occurrences; then the grace time and the run limit of both.
 */
export function HeartbeatScheduleFields({
  org,
  state,
  onChange,
  children,
}: {
  org: string;
  state: HeartbeatFormState;
  onChange: Dispatch<SetStateAction<HeartbeatFormState>>;
  children: ReactNode;
}) {
  const { t, i18n } = useTranslation("checks");
  const isCron = state.mode === "cron";
  const graceSeconds = amountSeconds(state.grace) ?? 0;
  const asked = useDebounce(`${state.cron.trim()}\n${state.timezone}\n${Math.max(0, graceSeconds)}`, 300);
  const [cron, timezone, grace] = asked.split("\n");
  // The proposed grace time follows the cron until the user writes one: the
  // times of the cron come first, without any.
  const proposing = isCron && state.graceProposed;
  const gaps = useSchedulePreview(org, { cron, timezone, graceSeconds: 0 }, proposing && cron !== "");
  const proposedGrace = gaps.data ? proposedGraceSeconds(gaps.data.shortestGapSeconds) : undefined;
  const preview = useSchedulePreview(
    org,
    { cron, timezone, graceSeconds: proposing ? (proposedGrace ?? 0) : Number(grace) },
    isCron && cron !== "" && (!proposing || proposedGrace !== undefined),
    true,
  );

  useEffect(() => {
    if (!proposing || proposedGrace === undefined) return;
    const proposed = amountOf(proposedGrace);
    onChange((current) =>
      current.graceProposed && (current.grace.value !== proposed.value || current.grace.unit !== proposed.unit)
        ? { ...current, grace: proposed }
        : current,
    );
  }, [proposing, proposedGrace, onChange]);

  const failure = (proposing ? gaps.error : null) ?? preview.error;
  const findings = failure instanceof ApiError ? (failure.fields ?? []) : [];
  const errorOf = (field: string) =>
    isCron ? findings.find((finding) => finding.name === field)?.message : undefined;
  const cronError =
    isCron && state.cron.trim() === ""
      ? t("validation.fieldRequired")
      : (errorOf("schedule.cron") ??
        (isCron && failure && findings.length === 0 ? t("form.heartbeat.previewFailed") : undefined));
  const graceError = amountError(state.grace, 0) ? t("form.heartbeat.graceInvalid") : errorOf("graceSeconds");
  const timezoneError = errorOf("schedule.timezone");

  return (
    <div className="space-y-4" data-testid="heartbeat-schedule-fields">
      <SegmentedControl
        size="md"
        className="max-w-full flex-wrap"
        value={state.mode}
        onValueChange={(mode) => onChange((current) => switchHeartbeatMode(current, mode))}
        aria-label={t("form.heartbeat.mode")}
        data-testid="heartbeat-mode"
        options={[
          { value: "interval", label: t("form.heartbeat.modeInterval"), testId: "heartbeat-mode-interval" },
          { value: "cron", label: t("form.heartbeat.modeCron"), testId: "heartbeat-mode-cron" },
        ]}
      />

      {isCron ? (
        <div className="space-y-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="min-w-0 space-y-2">
              <Label htmlFor="heartbeat-cron">{t("form.heartbeat.cron")}</Label>
              <Input
                id="heartbeat-cron"
                className="font-mono"
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                value={state.cron}
                onChange={(e) => onChange((current) => ({ ...current, cron: e.target.value }))}
                aria-invalid={cronError ? true : undefined}
                aria-describedby="heartbeat-cron-help"
                data-testid="heartbeat-cron-input"
              />
              {cronError && (
                <p className="text-sm text-destructive break-words" role="alert" data-testid="heartbeat-cron-error">
                  {cronError}
                </p>
              )}
              <p id="heartbeat-cron-help" className="text-xs text-muted-foreground">
                {t("form.heartbeat.cronHelp")}
              </p>
            </div>
            <div className="min-w-0 space-y-2">
              <Label htmlFor="heartbeat-timezone">{t("form.heartbeat.timezone")}</Label>
              <TimezoneCombobox
                id="heartbeat-timezone"
                value={state.timezone}
                onChange={(next) => onChange((current) => ({ ...current, timezone: next }))}
                placeholder={t("form.heartbeat.timezone")}
                searchPlaceholder={t("form.heartbeat.timezoneSearch")}
                emptyLabel={t("form.heartbeat.timezoneEmpty")}
                testId="heartbeat-timezone-select"
              />
              {timezoneError && (
                <p className="text-sm text-destructive" role="alert" data-testid="heartbeat-timezone-error">
                  {timezoneError}
                </p>
              )}
            </div>
          </div>
          <div className="flex flex-wrap gap-2" data-testid="heartbeat-cron-presets">
            {CRON_PRESETS.map((preset) => (
              <Button
                key={preset.label}
                type="button"
                size="sm"
                variant={state.cron.trim() === preset.cron ? "secondary" : "outline"}
                aria-pressed={state.cron.trim() === preset.cron}
                onClick={() => onChange((current) => ({ ...current, cron: preset.cron }))}
                data-testid={`heartbeat-cron-preset-${preset.label}`}
              >
                {t(`form.heartbeat.presets.${preset.label}`)}
              </Button>
            ))}
          </div>
        </div>
      ) : (
        children
      )}

      <div className="grid gap-4 sm:grid-cols-2">
        <AmountField
          id="heartbeat-grace"
          label={t("form.heartbeat.grace")}
          help={t("form.heartbeat.graceHelp")}
          error={graceError}
          amount={state.grace}
          onChange={(next) => onChange((current) => ({ ...current, grace: next, graceProposed: false }))}
        />
        <AmountField
          id="heartbeat-max-run"
          label={t("form.heartbeat.maxRun")}
          help={t("form.heartbeat.maxRunHelp")}
          error={amountError(state.maxRun, 1) ? t("form.heartbeat.maxRunInvalid") : undefined}
          amount={state.maxRun}
          onChange={(next) => onChange((current) => ({ ...current, maxRun: next, maxRunProposed: false }))}
        />
      </div>

      {isCron && !cronError && !timezoneError && preview.data && (
        <div className="rounded-md border bg-muted/40 p-3" aria-live="polite" data-testid="heartbeat-occurrences">
          <p className="mb-2 flex items-center gap-2 text-sm font-medium">
            {t("form.heartbeat.next", { timezone: state.timezone })}
            {preview.isFetching && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
          </p>
          <ul className="space-y-2 text-sm sm:space-y-1">
            {preview.data.occurrences.map((occurrence) => (
              <li
                key={occurrence.expectedAt}
                className="flex flex-col sm:flex-row sm:justify-between sm:gap-4"
                data-testid="heartbeat-occurrence"
              >
                <span className="tabular-nums">
                  {formatSignalTime(occurrence.expectedAt, i18n.language, timezone)}
                </span>
                <span className="tabular-nums text-muted-foreground">
                  {t("form.heartbeat.alertAt", {
                    time: formatSignalTime(occurrence.deadlineAt, i18n.language, timezone),
                  })}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
