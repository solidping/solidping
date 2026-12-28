import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { useEnableLivenessMonitor, type Check, type RegionDefinition } from "@/api/hooks";
import { locationOf, needsRelay, relaysConnections } from "@/components/checks/tunnel";

interface UseRelayLocationOptions {
  org: string;
  type: string;
  supportsTunnel: boolean;
  regions: readonly RegionDefinition[] | undefined;
  /** The org's tunnel candidates, the monitors of its locations included. */
  tunnelChecks: readonly Check[];
  tunnelCheckUid: string;
  onTunnelChange: (tunnelCheckUid: string) => void;
  /** A location became the way to the target: the check runs elsewhere. */
  onPicked: () => void;
}

/**
 * A private location whose agents cannot run a check type can still open its
 * connections: the check runs on SolidPing's servers, and its tunnel is the
 * location's liveness monitor. This is that choice, for the region picker and
 * for the tunnel selector.
 */
export function useRelayLocation({
  org,
  type,
  supportsTunnel,
  regions,
  tunnelChecks,
  tunnelCheckUid,
  onTunnelChange,
  onPicked,
}: UseRelayLocationOptions) {
  const { t } = useTranslation("checks");
  const enableMonitor = useEnableLivenessMonitor(org);

  const chosen = supportsTunnel
    ? locationOf(tunnelChecks.find((check) => check.uid === tunnelCheckUid))
    : undefined;

  const pick = (slug: string) => {
    const goThrough = (uid: string) => {
      onTunnelChange(uid);
      onPicked();
    };

    // Nobody hears of an offline location once its monitor is off, and a check
    // going through it then gives no result: turn it back on.
    const monitor = tunnelChecks.find((check) => locationOf(check) === slug);
    if (monitor?.enabled) {
      goThrough(monitor.uid);
      return;
    }

    const location = regions?.find((region) => region.slug === slug)?.name || slug;
    enableMonitor.mutate(slug.replace(/^@/, ""), {
      onSuccess: (enabled) => {
        goThrough(enabled.uid);
        toast.success(t("tunnel.location.monitorOn", { location }));
      },
      onError: () => toast.error(t("tunnel.location.monitorFailed", { location })),
    });
  };

  return {
    /** The location (`@home`) the check goes through, if any. */
    chosen,
    isPending: enableMonitor.isPending,
    /** The location's agents only open connections for this check type. */
    isOnlyWay: (region: RegionDefinition) => supportsTunnel && needsRelay(region, type),
    /** An agent of the location opens connections for this check type, even if
     * another one can run it. */
    isPossible: (region: RegionDefinition | undefined) =>
      supportsTunnel && region !== undefined && relaysConnections(region),
    /** The locations usable as a tunnel, the current one included even offline. */
    isOffered: (check: Check) => {
      const slug = locationOf(check);
      if (slug === undefined) return true;
      return (
        check.uid === tunnelCheckUid ||
        (regions ?? []).some((region) => region.slug === slug && relaysConnections(region))
      );
    },
    pick,
    clear: () => onTunnelChange(""),
  };
}
