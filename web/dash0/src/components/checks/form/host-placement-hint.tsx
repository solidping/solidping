import { Link } from "@tanstack/react-router";
import { AlertTriangle } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { CheckTypeInfo, RegionDefinition } from "@/api/hooks";
import { Alert, AlertDescription } from "@/components/ui/alert";

interface HostPlacementHintProps {
  org: string;
  type: string;
  checkTypeInfo: Pick<CheckTypeInfo, "advisory"> | undefined;
  /** Undefined while the list loads: the hint waits for it. */
  availableRegions: readonly RegionDefinition[] | undefined;
  privateRegionsOnly: boolean;
  /** The private locations page redirects everyone but the org's admins. */
  canManageLocations: boolean;
}

/**
 * Says, before the submit, that a host check only runs from private locations
 * (it measures the machine that runs it). Shown while the server restricts the
 * type (`advisory`, SaaS only) and the placement is not private-only yet.
 */
export function HostPlacementHint({
  org,
  type,
  checkTypeInfo,
  availableRegions,
  privateRegionsOnly,
  canManageLocations,
}: HostPlacementHintProps) {
  const { t } = useTranslation("checks");

  if (type !== "host" || !checkTypeInfo?.advisory || !availableRegions || privateRegionsOnly) {
    return null;
  }

  const hasPrivateLocation = availableRegions.some((region) => region.private);

  return (
    <Alert variant="warning" className="mt-2" data-testid="check-host-placement-hint">
      <AlertTriangle />
      <AlertDescription className="space-y-2">
        <span className="block">
          {hasPrivateLocation
            ? t("validation.placement.hostPrivateOnly")
            : t("form.hostNoPrivateLocation")}
        </span>
        {!hasPrivateLocation && canManageLocations && (
          <Link
            to="/orgs/$org/organization/private-locations"
            params={{ org }}
            className="underline"
            data-testid="check-host-private-locations-link"
          >
            {t("form.hostPrivateLocationLink")}
          </Link>
        )}
      </AlertDescription>
    </Alert>
  );
}
