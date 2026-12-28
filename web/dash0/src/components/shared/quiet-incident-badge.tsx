import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";

/**
 * The outline "quiet" badge of an incident whose check does not create
 * incidents automatically (issue #1826): it alerted, and nothing else.
 */
export function QuietIncidentBadge() {
  const { t } = useTranslation("incidents");

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge
          variant="outline"
          className="text-xs font-normal text-muted-foreground"
          data-testid="incident-quiet-badge"
        >
          {t("quiet.badge")}
        </Badge>
      </TooltipTrigger>
      <TooltipContent className="max-w-xs">{t("quiet.hint")}</TooltipContent>
    </Tooltip>
  );
}
