// The shared "Result script" editor (spec 2026-12-29-01): JavaScript that
// judges the result of any check, whatever its type.
//
// Like the IP version selector, it edits a well-known config key
// (`resultScript`) rather than belonging to a per-type `Fields` module, and
// which types show it is server-declared (`CheckTypeInfo.supportsResultScript`).
import CodeMirror from "@uiw/react-codemirror";
import { javascript } from "@codemirror/lang-javascript";
import { useTranslation } from "react-i18next";
import { Label } from "@/components/ui/label";
import { DocsLink } from "@/components/shared/docs-link";
import { cn } from "@/lib/utils";

/** Shown in the empty editor. Code, so it is not translated. */
const PLACEHOLDER = `return value.queue < 100;`;

export function ResultScriptEditor({
  value,
  onChange,
  error,
  errorId,
}: {
  value: string;
  onChange: (script: string) => void;
  error?: string;
  errorId?: string;
}) {
  const { t } = useTranslation("checks");
  return (
    <div className="space-y-3">
      <div className="flex items-start justify-between gap-3">
        <p className="text-xs text-muted-foreground">{t("resultScript.help")}</p>
        <DocsLink
          href="https://docs.solidping.io/features/result-script"
          className="shrink-0"
          testId="result-script-docs-link"
        />
      </div>
      <div className="space-y-2">
        <Label htmlFor="check-result-script">{t("misc.script")}</Label>
        <CodeMirror
          id="check-result-script"
          value={value}
          onChange={onChange}
          extensions={[javascript()]}
          placeholder={PLACEHOLDER}
          theme={document.documentElement.classList.contains("dark") ? "dark" : "light"}
          minHeight="120px"
          maxHeight="400px"
          className={cn("overflow-hidden rounded-md border text-sm", error && "border-destructive")}
          data-testid="check-result-script"
        />
        {error && (
          <p id={errorId} className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}
