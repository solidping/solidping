import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "@tanstack/react-router";
import { ListChecks, Loader2 } from "lucide-react";
import { toast } from "sonner";

import {
  useBulkUpdateChecks,
  useBulkUpdateChecksPreview,
  useChecksMatching,
  type BulkCheckFilters,
} from "@/api/hooks";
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
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";

const EVERY_CHECK: BulkCheckFilters = {};

/** Which checks of the organization do not notify the integration: a dry run
 * of the add over every check. */
function useChecksLacking(org: string, integrationUid: string, enabled: boolean) {
  const matching = useChecksMatching(org, EVERY_CHECK, enabled);
  const uids = useMemo(() => (matching.data ?? []).map((check) => check.uid), [matching.data]);
  const changes = useMemo(() => ({ integrations: { add: [integrationUid] } }), [integrationUid]);
  const preview = useBulkUpdateChecksPreview(org, uids, changes, enabled);

  return {
    total: uids.length,
    lacking: preview.data?.data.map((check) => check.uid) ?? [],
    having: preview.data?.skipped.filter((skip) => skip.reason === "unchanged").length ?? 0,
    ready: matching.isSuccess && (uids.length === 0 || preview.isSuccess),
  };
}

/** Confirms, with the count, then adds the integration to the checks that lack
 * it (spec 2026-12-28-03). */
export function AddToChecksDialog({
  org,
  integrationUid,
  open,
  onOpenChange,
}: {
  org: string;
  integrationUid: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation("integrations");
  const { t: tc } = useTranslation("common");
  const { lacking, total, ready } = useChecksLacking(org, integrationUid, open);
  const apply = useBulkUpdateChecks(org);

  const confirm = () => {
    apply.mutate(
      { checkUids: lacking, changes: { integrations: { add: [integrationUid] } } },
      {
        onSuccess: (result) => {
          const failed = result.skipped.filter((skip) => skip.reason !== "unchanged").length;
          toast.success(t("existingChecks.added", { count: result.data.length }));
          if (failed > 0) toast.warning(t("existingChecks.partial", { count: failed }));
          onOpenChange(false);
        },
        onError: () => {
          toast.error(t("existingChecks.failed"));
        },
      },
    );
  };

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent data-testid="add-to-checks-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle>{t("existingChecks.dialogTitle")}</AlertDialogTitle>
          <AlertDialogDescription data-testid="add-to-checks-summary">
            {ready ? (
              t("existingChecks.lacking", { count: lacking.length, total })
            ) : (
              <Loader2 className="h-4 w-4 animate-spin" />
            )}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <p className="text-sm text-muted-foreground">
          {t("existingChecks.someOnly")}{" "}
          <Link
            to="/orgs/$org/checks"
            params={{ org }}
            className="text-primary underline-offset-4 hover:underline"
            data-testid="add-to-checks-list-link"
          >
            {t("existingChecks.checksList")}
          </Link>
        </p>
        <AlertDialogFooter>
          <AlertDialogCancel>{tc("cancel")}</AlertDialogCancel>
          <AlertDialogAction
            onClick={(event) => {
              event.preventDefault();
              confirm();
            }}
            disabled={apply.isPending || lacking.length === 0}
            data-testid="add-to-checks-confirm"
          >
            {apply.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("existingChecks.confirm", { count: lacking.length })}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** The integration page's "Existing checks" card. */
export function ExistingChecksCard({
  org,
  integrationUid,
  onAdd,
}: {
  org: string;
  integrationUid: string;
  onAdd: () => void;
}) {
  const { t } = useTranslation("integrations");
  const { lacking, having, total, ready } = useChecksLacking(org, integrationUid, true);

  // No check: nothing to say. Checks the dry run could not evaluate (read-only
  // demo ones) must not read as "every check notifies".
  if (!ready || total === 0 || (lacking.length === 0 && having < total)) return null;

  return (
    <Card data-testid="integration-existing-checks">
      <CardHeader>
        <CardTitle className="text-base">{t("existingChecks.title")}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm text-muted-foreground" data-testid="integration-existing-checks-summary">
          {lacking.length > 0
            ? t("existingChecks.lacking", { count: lacking.length, total })
            : t("existingChecks.all")}
        </p>
        {lacking.length > 0 && (
          <Button variant="outline" size="sm" onClick={onAdd} data-testid="integration-add-to-checks-button">
            <ListChecks className="h-4 w-4" />
            {t("existingChecks.button")}…
          </Button>
        )}
      </CardContent>
    </Card>
  );
}
