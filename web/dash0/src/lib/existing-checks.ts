import { canNotify, type Integration } from "@/api/hooks";

/**
 * Whether to offer "add to existing checks" for an integration (spec
 * 2026-12-28-03): it has to be able to notify and be enabled, and binding is
 * not open to a viewer.
 */
export function offersExistingChecks(integration: Pick<Integration, "type" | "enabled">, isViewer: boolean) {
  return !isViewer && integration.enabled && canNotify(integration.type);
}
