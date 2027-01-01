import type * as React from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

interface TextFieldProps
  extends Omit<React.ComponentProps<"input">, "id" | "onChange"> {
  id: string;
  label: React.ReactNode;
  value: string;
  onChange: (value: string) => void;
  /** Defaults to `check-<id>-input`. */
  "data-testid"?: string;
}

/** A labelled text input of a check form. Other props go to the input. */
export function TextField({
  id,
  label,
  type = "text",
  onChange,
  "data-testid": testId = `check-${id}-input`,
  ...inputProps
}: TextFieldProps) {
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type={type}
        onChange={(e) => onChange(e.target.value)}
        data-testid={testId}
        {...inputProps}
      />
    </div>
  );
}
