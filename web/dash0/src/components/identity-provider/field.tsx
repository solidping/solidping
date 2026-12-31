import type { ReactNode } from "react";

import { Label } from "@/components/ui/label";
import type { FieldProblem } from "./messages";

/** A labelled input, with what it is for and what is wrong with it. */
export function Field({
  id,
  label,
  help,
  problem,
  children,
}: {
  id: string;
  label: string;
  help?: ReactNode;
  problem?: FieldProblem;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {problem && (
        <div className="space-y-1" role="alert" data-testid={`${id}-error`}>
          <p className="text-xs text-destructive">{problem.text}</p>
          {problem.detail && (
            <p className="break-words font-mono text-xs text-muted-foreground">{problem.detail}</p>
          )}
        </div>
      )}
      {help && <p className="text-xs text-muted-foreground">{help}</p>}
    </div>
  );
}
