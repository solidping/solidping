import type * as React from "react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { getFieldError } from "@/hooks/use-check-validation";
import { cn } from "@/lib/utils";
import { PortInput, PortRangeError } from "../port-input";
import type { FieldErrors } from "./common";
import { FieldErrorText, fieldErrorProps } from "./field-error";
import { applyHostInput } from "./ports";

interface HostPortState {
  host: string;
  port: string;
}

interface HostPortFieldProps<S extends HostPortState> {
  state: S;
  onChange: (state: S) => void;
  errors?: FieldErrors;
  hostPlaceholder: string;
  portPlaceholder: string;
  /** Prefix of the two test ids: `<prefix>-host-input`, `<prefix>-port-input`. */
  testIdPrefix?: string;
  /** Help text, rendered under the error messages. */
  children?: React.ReactNode;
}

/** The host and port inputs of a check form, side by side. */
export function HostPortField<S extends HostPortState>({
  state,
  onChange,
  errors = [],
  hostPlaceholder,
  portPlaceholder,
  testIdPrefix = "check",
  children,
}: HostPortFieldProps<S>) {
  const { t } = useTranslation("checks");
  return (
    <div className="space-y-2">
      <Label>{t("form.host")}</Label>
      <div className="flex gap-2">
        <Input
          {...fieldErrorProps(errors, "host")}
          id="host"
          type="text"
          placeholder={hostPlaceholder}
          value={state.host}
          onChange={(e) => onChange({ ...state, host: e.target.value })}
          className={cn(
            "flex-1",
            getFieldError(errors, "host") && "border-destructive",
          )}
          data-testid={`${testIdPrefix}-host-input`}
        />
        <Input
          {...fieldErrorProps(errors, "port")}
          id="port"
          type="number"
          placeholder={portPlaceholder}
          value={state.port}
          onChange={(e) => onChange({ ...state, port: e.target.value })}
          className={cn(
            "w-24",
            getFieldError(errors, "port") && "border-destructive",
          )}
          data-testid={`${testIdPrefix}-port-input`}
        />
      </div>
      <FieldErrorText errors={errors} field="host" />
      <FieldErrorText errors={errors} field="port" />
      {children}
    </div>
  );
}

/**
 * Same as HostPortField, for the types that accept a pasted `host:port` and
 * check the port range while typing.
 */
export function PastableHostPortField<S extends HostPortState>({
  state,
  onChange,
  errors = [],
  hostPlaceholder,
  portPlaceholder,
  children,
}: Omit<HostPortFieldProps<S>, "testIdPrefix">) {
  const { t } = useTranslation("checks");
  return (
    <div className="space-y-2">
      <Label>{t("form.host")}</Label>
      <div className="flex gap-2">
        <Input
          {...fieldErrorProps(errors, "host")}
          id="host"
          type="text"
          placeholder={hostPlaceholder}
          value={state.host}
          onChange={(e) => onChange(applyHostInput(state, e.target.value))}
          className={cn(
            "flex-1",
            getFieldError(errors, "host") && "border-destructive",
          )}
          data-testid="check-host-input"
        />
        <PortInput
          placeholder={portPlaceholder}
          value={state.port}
          onChange={(port) => onChange({ ...state, port })}
          invalid={Boolean(getFieldError(errors, "port"))}
        />
      </div>
      <PortRangeError value={state.port} />
      <FieldErrorText errors={errors} field="host" />
      <FieldErrorText errors={errors} field="port" />
      {children}
    </div>
  );
}
