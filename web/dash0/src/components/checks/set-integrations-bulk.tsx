import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Loader2 } from "lucide-react";
import { toast } from "sonner";

import { canNotify, useBulkUpdateChecks, useBulkUpdateChecksPreview, useIntegrations } from "@/api/hooks";
import { IntegrationOption, NoIntegrationYet } from "@/components/integrations/integration-option";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";

type Mode = "add" | "remove";

/**
 * The selection bar's "Integrations…" (spec 2026-12-28-03): adds integrations
 * to the selected checks, or removes them, leaving their other integrations
 * alone. A dry run of the bulk check PATCH states what would change before
 * anything does.
 */
export function SetIntegrationsBulkDialog({
  org,
  checkUids,
  open,
  onOpenChange,
  onApplied,
}: {
  org: string;
  checkUids: string[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called once applied, so the page can clear its selection. */
  onApplied: () => void;
}) {
  const { t } = useTranslation("checks");
  const { t: tc } = useTranslation("common");
  const [mode, setMode] = useState<Mode>("add");
  const [selected, setSelected] = useState<string[]>([]);

  const integrations = useIntegrations(org, { enabled: open });
  // Only an enabled integration is worth adding; a disabled one can be removed.
  const options = (integrations.data ?? []).filter(
    (item) => canNotify(item.type) && (mode === "remove" || item.enabled),
  );

  const changes = useMemo(
    () => (selected.length > 0 ? { integrations: { [mode]: selected } } : null),
    [mode, selected],
  );
  const preview = useBulkUpdateChecksPreview(org, checkUids, changes, open);
  const apply = useBulkUpdateChecks(org);

  const updatable = preview.data?.data.length ?? 0;
  const unchanged = preview.data?.skipped.filter((skip) => skip.reason === "unchanged").length ?? 0;
  const skipped = (preview.data?.skipped.length ?? 0) - unchanged;

  const reset = () => {
    setMode("add");
    setSelected([]);
  };

  const handleOpenChange = (next: boolean) => {
    if (!next) reset();
    onOpenChange(next);
  };

  const switchMode = (next: Mode) => {
    if (next === mode) return;
    setMode(next);
    setSelected([]);
  };

  const toggle = (uid: string) =>
    setSelected((current) => (current.includes(uid) ? current.filter((u) => u !== uid) : [...current, uid]));

  const confirm = () => {
    if (!changes) return;
    apply.mutate(
      { checkUids, changes },
      {
        onSuccess: (result) => {
          const failed = result.skipped.filter((skip) => skip.reason !== "unchanged").length;
          toast.success(t("bulkSelection.integrations.updated", { count: result.data.length }));
          if (failed > 0) toast.warning(t("bulkSelection.toggle.partial", { count: failed }));
          onApplied();
          handleOpenChange(false);
        },
        onError: () => {
          toast.error(t("bulkSelection.integrations.failed"));
        },
      },
    );
  };

  return (
    <AlertDialog open={open} onOpenChange={handleOpenChange}>
      <AlertDialogContent data-testid="set-integrations-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle>{t("bulkSelection.integrations.title", { count: checkUids.length })}</AlertDialogTitle>
          <AlertDialogDescription>{t("bulkSelection.integrations.pick")}</AlertDialogDescription>
        </AlertDialogHeader>
        <div className="flex gap-2" role="group">
          {(["add", "remove"] as const).map((item) => (
            <Button
              key={item}
              type="button"
              size="sm"
              variant={mode === item ? "default" : "outline"}
              aria-pressed={mode === item}
              onClick={() => switchMode(item)}
              data-testid={`set-integrations-mode-${item}`}
            >
              {t(`bulkSelection.integrations.${item}`)}
            </Button>
          ))}
        </div>
        {integrations.isLoading ? (
          <Loader2 className="h-4 w-4 animate-spin" />
        ) : options.length === 0 ? (
          <NoIntegrationYet org={org} help={t("bulkSelection.integrations.createHelp")} />
        ) : (
          <div className="max-h-64 space-y-1 overflow-y-auto" data-testid="set-integrations-options">
            {options.map((item) => (
              <IntegrationOption
                key={item.uid}
                id={`set-integrations-checkbox-${item.uid}`}
                rowTestId={`set-integrations-option-${item.uid}`}
                integration={item}
                checked={selected.includes(item.uid)}
                onToggle={toggle}
              />
            ))}
          </div>
        )}
        {mode === "remove" && (
          <p className="text-sm text-muted-foreground" data-testid="set-integrations-remove-warning">
            {t("bulkSelection.integrations.removeWarning")}
          </p>
        )}
        {selected.length > 0 && (
          <p className="text-sm" data-testid="set-integrations-preview">
            {preview.isLoading ? (
              <Loader2 className="h-4 w-4 animate-spin" />
            ) : preview.isError ? (
              t("bulkSelection.integrations.previewFailed")
            ) : (
              <>
                {t("bulkSelection.integrations.willUpdate", { count: updatable })}
                {unchanged > 0 && (
                  <>
                    {" "}
                    {t(`bulkSelection.integrations.unchanged_${mode}`, { count: unchanged })}
                  </>
                )}
                {skipped > 0 && <> {t("bulkSelection.integrations.willSkip", { count: skipped })}</>}
              </>
            )}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel>{tc("cancel")}</AlertDialogCancel>
          <AlertDialogAction
            onClick={(event) => {
              event.preventDefault();
              confirm();
            }}
            disabled={apply.isPending || selected.length === 0 || updatable === 0}
            data-testid="set-integrations-confirm"
          >
            {apply.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("bulkSelection.integrations.confirm")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
