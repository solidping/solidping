import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Loader2, Trash2 } from "lucide-react";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useOrgDomainMutations, useOrgDomains, type OrgDomain } from "@/api/identity-provider";
import { CopyableInline } from "@/components/shared/copyable-code";
import { DnsRecordRow } from "@/components/shared/dns-record-row";
import { QueryErrorView } from "@/components/shared/error-views";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { CollapsibleSection } from "@/components/ui/collapsible-section";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "./confirm-dialog";
import { Field } from "./field";
import { ManageDomain } from "./manage-domain";
import { errorText, fieldProblems, type FieldProblem } from "./messages";

const STATUS_VARIANTS = {
  pending: "warning",
  verified: "success",
  failing: "destructive",
} as const;

/** The domains the organization proves with a DNS record. */
export function DomainsCard({ org }: { org: string }) {
  const { t } = useTranslation("identityProvider");
  const { data: domains, error, refetch } = useOrgDomains(org);
  const { add, check, remove } = useOrgDomainMutations(org);
  const [name, setName] = useState("");
  const [problem, setProblem] = useState<FieldProblem>();
  const [removing, setRemoving] = useState<OrgDomain | null>(null);

  if (error) return <QueryErrorView error={error} org={org} onRetry={() => void refetch()} />;

  const onAdd = async () => {
    setProblem(undefined);
    try {
      await add.mutateAsync(name.trim());
      setName("");
    } catch (err) {
      const exists = err instanceof ApiError && err.code === "CONFLICT";
      setProblem(
        fieldProblems(err).domain ?? {
          text: exists ? t("errors.DOMAIN_EXISTS") : errorText(err),
        },
      );
    }
  };

  const onRemove = async (domain: OrgDomain) => {
    setRemoving(null);
    try {
      await remove.mutateAsync(domain.uid);
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  return (
    <Card data-testid="domains-card">
      <CardHeader>
        <CardTitle>{t("domains.title")}</CardTitle>
        <CardDescription>{t("domains.description")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {domains && domains.length > 0 && (
          <ul className="space-y-3">
            {domains.map((domain) => (
              <DomainRow
                key={domain.uid}
                org={org}
                domain={domain}
                checking={check.isPending && check.variables === domain.uid}
                onCheck={() =>
                  check.mutate(domain.uid, { onError: (err) => toast.error(errorText(err)) })
                }
                onRemove={() => setRemoving(domain)}
              />
            ))}
          </ul>
        )}

        <form
          className="flex flex-col gap-3 sm:flex-row sm:items-start"
          data-testid="domain-form"
          onSubmit={(event) => {
            event.preventDefault();
            void onAdd();
          }}
        >
          <div className="w-full sm:w-72">
            <Field id="domain-name" label={t("domains.label")} problem={problem}>
              <Input
                id="domain-name"
                value={name}
                onChange={(event) => setName(event.target.value)}
                placeholder="acme.com"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                data-testid="domain-input"
              />
            </Field>
          </div>
          <Button
            type="submit"
            variant="outline"
            className="sm:mt-[1.375rem]"
            disabled={!name.trim() || add.isPending}
            data-testid="domain-add"
          >
            {t("domains.add")}
          </Button>
        </form>
      </CardContent>

      <ConfirmDialog
        open={!!removing}
        title={t("domains.removeTitle", { domain: removing?.domain })}
        description={t("domains.removeDescription")}
        action={t("common:remove")}
        testId="domain-remove-dialog"
        onConfirm={() => removing && void onRemove(removing)}
        onClose={() => setRemoving(null)}
      />
    </Card>
  );
}

function DomainRow({
  org,
  domain,
  checking,
  onCheck,
  onRemove,
}: {
  org: string;
  domain: OrgDomain;
  checking: boolean;
  onCheck: () => void;
  onRemove: () => void;
}) {
  const { t, i18n } = useTranslation(["identityProvider", "common"]);
  const result = domain.lastCheckResult;

  const record = (
    <div className="space-y-3">
      <p className="text-sm text-muted-foreground">{t("domains.recordHelp")}</p>
      <DnsRecordRow record={domain.record} />
      <p className="flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground">
        {t("domains.recordHost")}
        <CopyableInline value={domain.record.host} label={t("common:dnsRecord.recordName")} />
      </p>
    </div>
  );

  return (
    <li className="space-y-3 rounded-md border p-3" data-testid={`domain-row-${domain.domain}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="flex min-w-0 flex-wrap items-center gap-2 font-medium">
          <span className="break-all">{domain.domain}</span>
          <Badge variant={STATUS_VARIANTS[domain.status]} data-testid="domain-status">
            {t(`domains.status.${domain.status}`)}
          </Badge>
        </p>
        <div className="flex items-center gap-1">
          <Button
            variant="outline"
            size="sm"
            onClick={onCheck}
            disabled={checking}
            data-testid="domain-check"
          >
            {checking && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("domains.check")}
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="text-destructive hover:text-destructive"
            onClick={onRemove}
            aria-label={t("common:removeItem", { item: domain.domain })}
            data-testid="domain-remove"
          >
            <Trash2 className="h-4 w-4" />
          </Button>
        </div>
      </div>

      {domain.status === "failing" && domain.lostAt && (
        <Alert variant="destructive" data-testid="domain-failing">
          <AlertTriangle className="h-4 w-4" />
          <AlertDescription>
            {t("domains.failing", {
              date: new Date(domain.lostAt).toLocaleDateString(i18n.language),
            })}
          </AlertDescription>
        </Alert>
      )}

      {result && result !== "found" && (
        <p className="break-words text-sm" data-testid="domain-check-result">
          {t(`domains.result.${result}`, { values: domain.foundValues?.join(", ") ?? "" })}
        </p>
      )}

      {domain.status === "verified" ? (
        <CollapsibleSection title={t("domains.record")} data-testid="domain-record">
          {record}
        </CollapsibleSection>
      ) : (
        record
      )}

      {domain.status !== "pending" && <ManageDomain org={org} domain={domain} />}
    </li>
  );
}
