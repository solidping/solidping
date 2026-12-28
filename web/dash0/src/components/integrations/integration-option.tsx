import { useTranslation } from "react-i18next";
import { Link } from "@tanstack/react-router";

import type { Integration } from "@/api/hooks";
import { IntegrationIcon, integrationLabel } from "@/components/integrations/integration-icon";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";

/** One integration to tick: checkbox, icon, name, type, "disabled" badge. */
export function IntegrationOption({
  id,
  integration,
  checked,
  onToggle,
  rowTestId,
}: {
  /** Id and data-testid of the checkbox. */
  id: string;
  integration: Integration;
  checked: boolean;
  onToggle: (uid: string) => void;
  rowTestId?: string;
}) {
  const { t } = useTranslation("checks");

  return (
    <label
      htmlFor={id}
      className="flex items-center gap-2 rounded-md border p-2 cursor-pointer hover:bg-muted/50"
      data-testid={rowTestId}
    >
      <Checkbox id={id} data-testid={id} checked={checked} onCheckedChange={() => onToggle(integration.uid)} />
      <IntegrationIcon type={integration.type} className="h-4 w-4 text-muted-foreground" />
      <span className="text-sm flex-1 truncate">{integration.name}</span>
      <span className="text-xs text-muted-foreground">{integrationLabel(integration.type)}</span>
      {!integration.enabled && (
        <Badge variant="outline" className="text-xs">
          {t("form.disabledBadge")}
        </Badge>
      )}
    </label>
  );
}

/** The empty state of an integration picker, with its link to create one. */
export function NoIntegrationYet({ org, help }: { org: string; help: string }) {
  const { t } = useTranslation("checks");

  return (
    <div className="rounded border border-dashed p-3 text-sm text-muted-foreground" data-testid="notify-via-empty">
      {t("form.noChannelsYet")}{" "}
      <Link
        to="/orgs/$org/integrations/new"
        params={{ org }}
        data-testid="notify-via-create-link"
        className="font-medium text-primary underline-offset-4 hover:underline"
      >
        {t("form.createOneChannel")}
      </Link>{" "}
      {help}
    </div>
  );
}
