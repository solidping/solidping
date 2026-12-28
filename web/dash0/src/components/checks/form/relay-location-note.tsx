import { useTranslation } from "react-i18next";
import { Waypoints } from "lucide-react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";

interface RelayLocationNoteProps {
  /** The location's display name. */
  location: string;
  onRemove: () => void;
}

/** Says where a check that goes through a private location runs, next to the
 * regions: the location is not one of them. */
export function RelayLocationNote({ location, onRemove }: RelayLocationNoteProps) {
  const { t } = useTranslation("checks");

  return (
    <Alert className="mt-2" data-testid="check-relay-location-note">
      <Waypoints />
      <AlertDescription className="space-y-1">
        <span className="block font-medium text-foreground">
          {t("tunnel.location.runsThrough", { location })}
        </span>
        <span className="block text-xs">{t("tunnel.location.help")}</span>
        <Button
          type="button"
          variant="link"
          size="sm"
          className="h-auto p-0 text-xs"
          onClick={onRemove}
          data-testid="check-relay-location-remove"
        >
          {t("tunnel.location.remove")}
        </Button>
      </AlertDescription>
    </Alert>
  );
}
