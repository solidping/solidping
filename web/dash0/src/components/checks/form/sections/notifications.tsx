import { useTranslation } from "react-i18next";
import { Link } from "@tanstack/react-router";
import { Label } from "@/components/ui/label";
import { canNotify } from "@/api/hooks";
import type { Integration } from "@/api/hooks";
import {
  IntegrationOption,
  NoIntegrationYet,
} from "@/components/integrations/integration-option";

interface NotifyViaSectionProps {
  org: string;
  connections: Integration[] | undefined;
  selected: string[];
  onToggle: (uid: string) => void;
}

// NotifyViaSection is the always-visible Notifications section of the check
// form: pick which notify-capable integrations get paged when the check fails.
export function NotifyViaSection({
  org,
  connections,
  selected,
  onToggle,
}: NotifyViaSectionProps) {
  // Only notify-capable integrations can be bound as notification targets —
  // data sources (e.g. Freebox) never appear here. This is the visible half of
  // the silent-no-op bug fix.
  const list = (connections ?? []).filter((c) => canNotify(c.type));
  // Disabled channels stay listed if currently bound so the user can unbind
  // them; otherwise they're hidden from the picker.
  const visible = list.filter((c) => c.enabled || selected.includes(c.uid));
  const { t } = useTranslation("checks");

  if (visible.length === 0) {
    return (
      <div className="space-y-2" data-testid="notify-via-section">
        <Label>{t("form.notifyVia")}</Label>
        <NoIntegrationYet org={org} help={t("form.notifyViaCreateHelp")} />
      </div>
    );
  }

  return (
    <div className="space-y-2" data-testid="notify-via-section">
      <Label>{t("form.notifyVia")}</Label>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        {visible.map((c) => (
          <IntegrationOption
            key={c.uid}
            id={`notify-via-${c.uid}`}
            integration={c}
            checked={selected.includes(c.uid)}
            onToggle={onToggle}
          />
        ))}
      </div>
      <p className="text-xs text-muted-foreground">
        {t("form.notifyViaSelectedHelp")}{" "}
        <Link
          to="/orgs/$org/integrations"
          params={{ org }}
          className="text-primary underline-offset-4 hover:underline"
        >
          {t("form.manageChannels")}
        </Link>
      </p>
    </div>
  );
}
