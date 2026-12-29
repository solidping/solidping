// Tunnel-edge helpers shared by the check-detail components. Kept out of the
// component file so fast-refresh stays happy (components-only exports there).
import type { Check, RegionDefinition } from "@/api/hooks";

// TUNNEL_CHECK_UID_KEY is the well-known config key referencing the tunnel
// check (ssh, socks5 or a private location's monitor) a probe is dialed
// through. It mirrors the backend constant of the same name.
export const TUNNEL_CHECK_UID_KEY = "tunnelCheckUid";

/** The monitor of a private location: as a tunnel, it stands for the location,
 * whose agents open the connections. */
export const LOCATION_CHECK_TYPE = "private-location";

/** The check types usable as a tunnel, as the `?type=` list filter. */
export const TUNNEL_CHECK_TYPES = `ssh,socks5,${LOCATION_CHECK_TYPE}`;

/** Reports whether a check of this type can be referenced as a tunnel. */
export function isTunnelType(type: string | undefined): boolean {
  return type === "ssh" || type === "socks5" || type === LOCATION_CHECK_TYPE;
}

/** The private location (`@home`) a monitor watches. Undefined for any other check. */
export function locationOf(check: Pick<Check, "type" | "config"> | undefined): string | undefined {
  if (check?.type !== LOCATION_CHECK_TYPE) return undefined;
  const region = check.config?.region;
  return typeof region === "string" && region !== "" ? region : undefined;
}

/** Reports whether a live agent of the location opens connections for checks
 * that run elsewhere. */
export function relaysConnections(region: Pick<RegionDefinition, "private" | "capabilities">): boolean {
  return region.private === true && region.capabilities?.relay === "yes";
}

/** Reports whether the location's agents cannot run this check type themselves
 * but relay connections: the check then runs elsewhere, through the location. */
export function needsRelay(region: Pick<RegionDefinition, "private" | "capabilities">, type: string): boolean {
  return (
    relaysConnections(region) &&
    region.capabilities?.[`check-type-${type.replace(/_/g, "-")}`] === "no"
  );
}

/** The regions a check going through a location can run in: an agent never
 * opens the connection of another one. */
export function withoutLocations(regions: readonly string[]): string[] {
  return regions.filter((slug) => !slug.startsWith("@"));
}

/** Reads the tunnel reference off a check's config, or undefined when direct. */
export function tunnelCheckUidOf(check: Check | undefined): string | undefined {
  const value = check?.config?.[TUNNEL_CHECK_UID_KEY];
  return typeof value === "string" && value !== "" ? value : undefined;
}

/** The best human label for a check: name, else slug, else uid. */
export function checkLabel(check: Check): string {
  return check.name || check.slug || check.uid;
}
