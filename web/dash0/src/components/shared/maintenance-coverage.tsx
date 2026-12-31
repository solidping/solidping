import { useTranslation } from "react-i18next";

import { useCheckGroups, useChecksByUids } from "@/api/hooks";
import { coveredCheckCount } from "@/lib/check-group-tree";

export interface MaintenanceCoverageProps {
  org: string;
  checkUids: string[];
  checkGroupUids: string[];
  "data-testid"?: string;
}

const NONE: string[] = [];

/**
 * "Total: 12 checks, sub-groups included": how many checks a maintenance window
 * covers, so that picking a parent group visibly covers what is under it.
 * Renders nothing while the selection is empty or still loading.
 */
export function MaintenanceCoverage({
  org,
  checkUids,
  checkGroupUids,
  "data-testid": testid,
}: MaintenanceCoverageProps) {
  const { t } = useTranslation("maintenanceWindows");
  const hasGroups = checkGroupUids.length > 0;
  const { data: groups } = useCheckGroups(org);
  // A single check may also be in a selected group: its own group is needed to
  // count it once. Without groups the selection is the count.
  const picked = useChecksByUids(org, hasGroups ? checkUids : NONE);

  if (!hasGroups && checkUids.length === 0) return null;
  if (hasGroups && (!groups || picked.some((q) => q.isPending))) return null;

  const count = hasGroups
    ? coveredCheckCount(
        groups ?? [],
        checkGroupUids,
        picked.map((q) => q.data ?? {}),
      )
    : checkUids.length;

  return (
    <p className="text-sm text-muted-foreground" data-testid={testid} aria-live="polite">
      {t(hasGroups ? "coverageWithGroups" : "coverage", {
        checks: t("checksCount", { count }),
      })}
    </p>
  );
}
