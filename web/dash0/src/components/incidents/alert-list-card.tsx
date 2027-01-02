import { useTranslation } from "react-i18next";
import { ExternalLink } from "lucide-react";
import type { IncidentDetail } from "@/api/hooks";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { TimeAgo } from "@/components/ui/time-ago";
import { httpLink, incidentAlerts, isAlertEnded } from "@/lib/alert-source";

/**
 * The alerts of an incident opened by an alert source (spec 2027-01-02-02):
 * the last list the tool sent, and the link to the tool.
 */
export function AlertListCard({ incident }: { incident: IncidentDetail }) {
  const { t } = useTranslation("incidents");
  const { alerts, total, externalUrl } = incidentAlerts(incident);

  if (!incident.alertSource || (alerts.length === 0 && !externalUrl)) return null;

  return (
    <Card data-testid="incident-alerts-card">
      <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2 space-y-0">
        <div className="min-w-0 space-y-1.5">
          <CardTitle>{t("alerts.title")}</CardTitle>
          <CardDescription data-testid="incident-alerts-count">
            {total > alerts.length
              ? t("alerts.truncated", { shown: alerts.length, total })
              : t("alerts.description")}
          </CardDescription>
        </div>
        {externalUrl && (
          <Button
            asChild
            variant="outline"
            size="sm"
            className="max-w-full"
            data-testid="incident-alert-open-tool"
          >
            <a
              href={externalUrl}
              target="_blank"
              rel="noopener noreferrer"
              data-testid="incident-alert-open-tool"
            >
              <ExternalLink className="h-4 w-4 shrink-0" />
              <span className="truncate">
                {t("alerts.openIn", { name: incident.alertSource.name })}
              </span>
            </a>
          </Button>
        )}
      </CardHeader>
      {alerts.length > 0 && (
        <CardContent>
          <ul className="divide-y">
            {alerts.map((alert, index) => {
              const ended = isAlertEnded(alert.status);
              const link = httpLink(alert.generatorUrl);
              const labels = Object.entries(alert.labels ?? {});
              return (
                <li
                  key={index}
                  className="space-y-1.5 py-3 first:pt-0 last:pb-0"
                  data-testid="incident-alert"
                  data-status={ended ? "ended" : "firing"}
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant={ended ? "secondary" : "outline"} className="text-xs">
                      {ended ? t("alerts.ended") : t("alerts.firing")}
                    </Badge>
                    <span className="min-w-0 text-sm font-medium [overflow-wrap:anywhere]">
                      {alert.summary || alert.labels?.alertname}
                    </span>
                    {alert.startsAt && (
                      <TimeAgo
                        date={alert.startsAt}
                        className="ml-auto text-xs text-muted-foreground"
                      />
                    )}
                    {link && (
                      <a
                        href={link}
                        target="_blank"
                        rel="noopener noreferrer"
                        aria-label={t("alerts.openAlert")}
                        className="text-primary hover:underline"
                        data-testid="incident-alert-link"
                      >
                        <ExternalLink className="h-3.5 w-3.5" />
                      </a>
                    )}
                  </div>
                  {labels.length > 0 && (
                    <div className="flex flex-wrap gap-1">
                      {labels.map(([name, value]) => (
                        <span
                          key={name}
                          className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground [overflow-wrap:anywhere]"
                        >
                          {name}={value}
                        </span>
                      ))}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        </CardContent>
      )}
    </Card>
  );
}
