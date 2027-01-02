import { useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { AlertTriangle } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  canNotify,
  useEscalationPolicies,
  useIncidents,
  useIntegrations,
  useOrgSettings,
  type Integration,
} from "@/api/hooks";
import { CopyableCode } from "@/components/shared/copyable-code";
import { IncidentKindChip } from "@/components/shared/incident-kind-chip";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { TimeAgo } from "@/components/ui/time-ago";
import { useLiveSubscription } from "@/contexts/LiveEventsContext";
import {
  ALERT_TOOLS,
  alertSourceAddress,
  alertSourceToken,
  alertToolConfig,
  type AlertTool,
} from "@/lib/alert-source";

/** Product names, the same in every language. */
const TOOL_NAMES: Record<Exclude<AlertTool, "other">, string> = {
  alertmanager: "Alertmanager",
  grafana: "Grafana",
  datadog: "Datadog",
  openobserve: "OpenObserve",
};

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 space-y-1.5">
      <div className="text-sm font-medium">{label}</div>
      {children}
    </div>
  );
}

/**
 * Where the other tool posts its alerts: the address, the token, and one
 * configuration to copy per tool (spec 2027-01-02-02).
 */
export function AlertSourceSetupCard({
  org,
  integration,
}: {
  org: string;
  integration: Integration;
}) {
  const { t } = useTranslation("integrations");
  const [tool, setTool] = useState<string>("alertmanager");
  const address = alertSourceAddress(window.location.origin, org, integration);
  const token = alertSourceToken(integration);
  const config = alertToolConfig(address, token);
  const note = (key: string) => (
    <p className="text-sm text-muted-foreground" data-testid={`alert-tool-note-${tool}`}>
      {t(`alertSource.${key}`)}
    </p>
  );

  return (
    <Card data-testid="alert-source-setup">
      <CardHeader>
        <CardTitle className="text-base">{t("alertSource.title")}</CardTitle>
        <CardDescription>{t("alertSource.description")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <Field label={t("alertSource.address")}>
          <CopyableCode
            code={address}
            data-testid="alert-source-address"
            copyTestId="alert-source-address-copy"
          />
        </Field>
        <Field label={t("alertSource.token")}>
          {token ? (
            <CopyableCode
              code={token}
              secret
              data-testid="alert-source-token"
              copyTestId="alert-source-token-copy"
            />
          ) : (
            <p className="text-sm text-muted-foreground" data-testid="alert-source-token-hidden">
              {t("alertSource.tokenHidden")}
            </p>
          )}
        </Field>

        <Tabs value={tool} onValueChange={setTool}>
          <TabsList className="h-auto max-w-full flex-wrap self-start">
            {ALERT_TOOLS.map((name) => (
              <TabsTrigger key={name} value={name} data-testid={`alert-tool-${name}`}>
                {name === "other" ? t("alertSource.other") : TOOL_NAMES[name]}
              </TabsTrigger>
            ))}
          </TabsList>
          <TabsContent value="alertmanager" className="min-w-0 space-y-3">
            <CopyableCode
              code={config.alertmanager}
              secret
              data-testid="alert-config-alertmanager"
              copyTestId="alert-config-alertmanager-copy"
            />
            {note("alertmanagerNote")}
          </TabsContent>
          <TabsContent value="grafana" className="min-w-0 space-y-3">
            <p className="text-sm">{t("alertSource.grafanaSteps")}</p>
            {note("grafanaNote")}
          </TabsContent>
          <TabsContent value="datadog" className="min-w-0 space-y-3">
            <p className="text-sm">{t("alertSource.datadogSteps")}</p>
            <Field label={t("alertSource.datadogPayload")}>
              <CopyableCode code={config.datadogPayload} data-testid="alert-config-datadog" />
            </Field>
            <Field label={t("alertSource.datadogHeaders")}>
              <CopyableCode
                code={config.datadogHeaders}
                secret
                data-testid="alert-config-datadog-headers"
              />
            </Field>
            {note("datadogNote")}
          </TabsContent>
          <TabsContent value="openobserve" className="min-w-0 space-y-3">
            <p className="text-sm">{t("alertSource.openobserveSteps")}</p>
            <Field label={t("alertSource.openobserveTemplate")}>
              <CopyableCode
                code={config.openobserveTemplate}
                data-testid="alert-config-openobserve"
              />
            </Field>
            {note("openobserveNote")}
            <Field label={t("alertSource.openobserveHeader")}>
              <CopyableCode
                code={config.openobserveHeader}
                secret
                data-testid="alert-config-openobserve-header"
              />
            </Field>
          </TabsContent>
          <TabsContent value="other" className="min-w-0 space-y-3">
            <CopyableCode
              code={config.curl}
              secret
              data-testid="alert-config-other"
              copyTestId="alert-config-other-copy"
            />
            {note("otherNote")}
          </TabsContent>
        </Tabs>
      </CardContent>
    </Card>
  );
}

/** The last incident of a source, with a link to all of them. */
export function AlertSourceIncidentsCard({
  org,
  integrationUid,
}: {
  org: string;
  integrationUid: string;
}) {
  const { t } = useTranslation("integrations");
  useLiveSubscription({ entity: "incidents" });
  const { data, isLoading, isError } = useIncidents(org, { integrationUid, size: 1 });
  const last = data?.data?.[0];

  return (
    <Card data-testid="alert-source-incidents">
      <CardHeader>
        <CardTitle className="text-base">{t("alertSource.lastTitle")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        {isLoading && <Skeleton className="h-8 w-full" />}
        {isError && (
          <p className="text-sm text-destructive" data-testid="alert-source-incidents-failed">
            {t("alertSource.lastFailed")}
          </p>
        )}
        {!isLoading && !isError && !last && (
          <p className="text-sm text-muted-foreground" data-testid="alert-source-no-alert">
            {t("alertSource.none")}
          </p>
        )}
        {last && (
          <>
            <div
              className="flex flex-wrap items-center gap-2"
              data-testid="alert-source-last-incident"
            >
              <IncidentKindChip kind="alert" state={last.state} />
              <Link
                to="/orgs/$org/incidents/$incidentUid"
                params={{ org, incidentUid: last.uid! }}
                className="min-w-0 text-sm font-medium hover:underline [overflow-wrap:anywhere]"
                data-testid="alert-source-last-link"
              >
                {last.title}
              </Link>
              {last.startedAt && (
                <TimeAgo date={last.startedAt} className="text-xs text-muted-foreground" />
              )}
            </div>
            <Button
              asChild
              variant="outline"
              size="sm"
              data-testid="alert-source-all-incidents"
            >
              <Link
                to="/orgs/$org/incidents"
                params={{ org }}
                search={{
                  state: "all" as const,
                  showSuppressed: undefined,
                  checkUid: undefined,
                  integrationUid,
                }}
                data-testid="alert-source-all-incidents"
              >
                {t("alertSource.all")}
              </Link>
            </Button>
          </>
        )}
      </CardContent>
    </Card>
  );
}

/**
 * Warns that nobody would be told: the organization has no default channel,
 * and neither the source nor the organization has an escalation policy. Shown
 * to the administrators, who can read the organization's settings and fix it.
 */
export function AlertSourceSilentWarning({
  org,
  integration,
}: {
  org: string;
  integration: Integration;
}) {
  const { t } = useTranslation("integrations");
  const { data: integrations } = useIntegrations(org);
  const { data: settings } = useOrgSettings(org);
  const { data: policies } = useEscalationPolicies(org);

  if (!integrations || !settings || !policies) return null;

  const exists = (uid: unknown) => policies.some((policy) => policy.uid === uid);
  const told =
    integrations.some((channel) => channel.isDefault && channel.enabled && canNotify(channel.type)) ||
    exists(integration.settings?.escalationPolicyUid) ||
    exists(settings.defaultEscalationPolicyUid);

  if (told) return null;

  return (
    <Alert variant="warning" data-testid="alert-source-silent">
      <AlertTriangle className="h-4 w-4" />
      <AlertDescription>{t("alertSource.nobodyTold")}</AlertDescription>
    </Alert>
  );
}
