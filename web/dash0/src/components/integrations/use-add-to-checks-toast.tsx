import { useTranslation } from "react-i18next";
import { useNavigate } from "@tanstack/react-router";
import { toast } from "sonner";

import { countChecksLackingIntegration, type Integration } from "@/api/hooks";
import { Button } from "@/components/ui/button";
import { offersExistingChecks } from "@/lib/existing-checks";

/**
 * A success toast that also offers "Add to existing checks…" once it knows a
 * check lacks the integration. The action opens the dialog on the
 * integration's page; nothing opens by itself.
 */
export function useAddToChecksToast(org: string) {
  const { t } = useTranslation("integrations");
  const navigate = useNavigate();

  return (message: string, integration: Pick<Integration, "uid" | "type" | "enabled">) => {
    const id = toast.success(message);
    // Who can save an integration is an admin, never a viewer.
    if (!offersExistingChecks(integration, false)) return;

    countChecksLackingIntegration(org, integration.uid)
      .then((count) => {
        if (count === 0) return;
        toast.success(message, {
          id,
          duration: 10_000,
          action: (
            <Button
              size="sm"
              variant="outline"
              className="ml-auto"
              data-testid="toast-add-to-checks"
              onClick={() => {
                toast.dismiss(id);
                void navigate({
                  to: "/orgs/$org/integrations/$integrationUid",
                  params: { org, integrationUid: integration.uid },
                  search: { addToChecks: true },
                });
              }}
            >
              {t("existingChecks.button")}…
            </Button>
          ),
        });
      })
      // The action is a shortcut: the card of the page stays without it.
      .catch(() => {});
  };
}
