import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Loader2 } from "lucide-react";
import { toast } from "sonner";

import {
  useBulkUpdateChecks,
  useBulkUpdateChecksPreview,
  useDependencyGraph,
  type BulkUpdateChecksResponse,
  type DependencyKind,
} from "@/api/hooks";
import { CheckPicker } from "@/components/shared/check-picker";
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
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

/** Sorts the checks left alone by what the summary says about them. */
function splitSkipped(skipped: BulkUpdateChecksResponse["skipped"]) {
  const unchanged = skipped.filter((skip) => skip.reason === "unchanged");
  const self = skipped.filter((skip) => skip.code === "DEPENDENCY_SELF");
  const loops = skipped.filter((skip) => skip.code === "DEPENDENCY_CYCLE");
  return {
    unchanged: unchanged.length,
    self: self.length,
    loops,
    others: skipped.length - unchanged.length - self.length - loops.length,
  };
}

/**
 * The selection bar's "Depends on…" (spec 2026-12-28-04): gives one parent
 * check to the selected checks, leaving their other parents alone. A dry run of
 * the bulk check PATCH states what would change before anything does. The
 * parent may be one of the selected checks: it is then skipped.
 */
export function AddDependencyBulkDialog({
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
  const { t } = useTranslation(["checks", "dependencies", "common"]);
  const [parent, setParent] = useState<{ uid: string; label: string } | null>(null);
  const [kind, setKind] = useState<DependencyKind>("hard");
  const [description, setDescription] = useState("");

  // Without the description, which changes nothing to the answer: no dry run
  // per keystroke.
  const changes = useMemo(
    () => (parent ? { dependsOn: { parentCheckUid: parent.uid, kind } } : null),
    [parent, kind],
  );
  const preview = useBulkUpdateChecksPreview(org, checkUids, changes, open);
  const apply = useBulkUpdateChecks(org);

  const updatable = preview.data?.data.length ?? 0;
  const skipped = splitSkipped(preview.data?.skipped ?? []);

  // A check that would close a loop has a dependency, so the graph names it.
  const graph = useDependencyGraph(org, { enabled: open && skipped.loops.length > 0 });
  const loopNames = skipped.loops.map(
    (skip) => graph.data?.nodes.find((node) => node.uid === skip.uid)?.name || skip.slug || skip.uid,
  );

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setParent(null);
      setKind("hard");
      setDescription("");
    }
    onOpenChange(next);
  };

  const confirm = () => {
    if (!changes) return;
    const text = description.trim();
    apply.mutate(
      { checkUids, changes: { dependsOn: { ...changes.dependsOn, ...(text && { description: text }) } } },
      {
        onSuccess: (result) => {
          const { loops, others } = splitSkipped(result.skipped);
          const left = loops.length + others;
          if (result.data.length === 0 && left > 0) {
            toast.error(t("checks:bulkSelection.dependsOn.failed"));
            return;
          }
          toast.success(t("checks:bulkSelection.dependsOn.updated", { count: result.data.length }));
          if (left > 0) toast.warning(t("checks:bulkSelection.toggle.partial", { count: left }));
          onApplied();
          handleOpenChange(false);
        },
        onError: () => {
          toast.error(t("checks:bulkSelection.dependsOn.failed"));
        },
      },
    );
  };

  return (
    <AlertDialog open={open} onOpenChange={handleOpenChange}>
      <AlertDialogContent data-testid="add-dependency-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle>{t("checks:bulkSelection.dependsOn.title", { count: checkUids.length })}</AlertDialogTitle>
          <AlertDialogDescription>{t("checks:bulkSelection.dependsOn.pick")}</AlertDialogDescription>
        </AlertDialogHeader>
        <div className="min-w-0 space-y-3">
          <CheckPicker
            org={org}
            modal
            value={parent?.uid}
            selectedLabel={parent?.label}
            onChange={(uid, check) =>
              setParent(uid ? { uid, label: check?.name || check?.slug || uid } : null)
            }
            triggerTestId="add-dependency-parent"
          />
          <div className="space-y-1">
            <Label htmlFor="add-dependency-kind">{t("dependencies:kind")}</Label>
            <Select value={kind} onValueChange={(value) => setKind(value as DependencyKind)}>
              <SelectTrigger id="add-dependency-kind" data-testid="add-dependency-kind">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="hard">{t("dependencies:kindHard")}</SelectItem>
                <SelectItem value="soft">{t("dependencies:kindSoft")}</SelectItem>
              </SelectContent>
            </Select>
            <p className="text-xs text-muted-foreground">
              {t("dependencies:kindHard")}: {t("dependencies:kindHardTooltip")}. {t("dependencies:kindSoft")}:{" "}
              {t("dependencies:kindSoftTooltip")}.
            </p>
          </div>
          <div className="space-y-1">
            <Label htmlFor="add-dependency-description">{t("dependencies:description")}</Label>
            <Input
              id="add-dependency-description"
              value={description}
              onChange={(event) => setDescription(event.target.value)}
              placeholder={t("dependencies:descriptionPlaceholder")}
              data-testid="add-dependency-description"
            />
          </div>
          {parent && (
            <div className="space-y-1 text-sm" data-testid="add-dependency-preview">
              {preview.isLoading ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : preview.isError ? (
                <p>{t("checks:bulkSelection.dependsOn.previewFailed")}</p>
              ) : (
                <>
                  <p className="break-words" data-testid="add-dependency-summary">
                    {[
                      t("checks:bulkSelection.dependsOn.willUpdate", { count: updatable, name: parent.label }),
                      skipped.unchanged > 0 &&
                        t("checks:bulkSelection.dependsOn.unchanged", { count: skipped.unchanged }),
                      skipped.self > 0 && t("checks:bulkSelection.dependsOn.self"),
                      skipped.loops.length > 0 &&
                        t("checks:bulkSelection.dependsOn.loop", { count: skipped.loops.length }),
                      skipped.others > 0 &&
                        t("checks:bulkSelection.dependsOn.willSkip", { count: skipped.others }),
                    ]
                      .filter(Boolean)
                      .join(" ")}
                  </p>
                  {loopNames.length > 0 && (
                    <ul
                      className="max-h-24 list-disc overflow-y-auto pl-5 text-muted-foreground"
                      data-testid="add-dependency-loops"
                    >
                      {loopNames.map((name, index) => (
                        <li key={skipped.loops[index].uid} className="break-words">
                          {name}
                        </li>
                      ))}
                    </ul>
                  )}
                </>
              )}
            </div>
          )}
        </div>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("common:cancel")}</AlertDialogCancel>
          <AlertDialogAction
            onClick={(event) => {
              event.preventDefault();
              confirm();
            }}
            disabled={apply.isPending || !parent || updatable === 0}
            data-testid="add-dependency-confirm"
          >
            {apply.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("checks:bulkSelection.dependsOn.confirm")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
