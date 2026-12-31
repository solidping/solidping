import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle, Loader2 } from "lucide-react";

import {
  useIdentityProvider,
  useOrgDomainAccounts,
  useOrgDomainMutations,
  type OrgDomain,
  type OrgDomainAccounts,
} from "@/api/identity-provider";
import { Alert, AlertDescription } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ConfirmDialog } from "./confirm-dialog";
import { errorText } from "./messages";

/**
 * Whether the accounts of a verified domain can only sign in with the
 * connection. It applies at once and to everybody on the domain, so turning it
 * on first shows who that is.
 */
export function ManageDomain({ org, domain }: { org: string; domain: OrgDomain }) {
  const { t, i18n } = useTranslation("identityProvider");
  const { data: connection } = useIdentityProvider({ org });
  const { manage } = useOrgDomainMutations(org);
  const [asking, setAsking] = useState<"start" | "stop">();
  const [error, setError] = useState<string>();

  const managed = !!domain.managedAt;
  const available = managed || !!connection?.active;
  const provider = connection?.name ?? "";
  const id = `domain-managed-${domain.uid}`;

  const ask = (next: "start" | "stop") => {
    setError(undefined);
    setAsking(next);
  };

  const save = async (next: boolean) => {
    setError(undefined);
    try {
      await manage.mutateAsync({ uid: domain.uid, managed: next });
      setAsking(undefined);
    } catch (err) {
      setError(errorText(err));
      if (!next) setAsking(undefined);
    }
  };

  let help = t("domains.managed.off", { provider });
  if (domain.managedAt) {
    help = t("domains.managed.on", {
      provider,
      date: new Date(domain.managedAt).toLocaleDateString(i18n.language),
    });
  } else if (!available) {
    help = t("domains.managed.needsConnection");
  }

  return (
    <div className="space-y-2 border-t pt-3">
      <div className="flex items-start justify-between gap-4">
        <div className="space-y-1">
          <Label htmlFor={id}>{t("domains.managed.label")}</Label>
          <p id={`${id}-help`} className="text-sm text-muted-foreground" data-testid="domain-managed-help">
            {help}
          </p>
        </div>
        <Switch
          id={id}
          aria-describedby={`${id}-help`}
          checked={managed}
          disabled={!available || manage.isPending}
          onCheckedChange={(next) => ask(next ? "start" : "stop")}
          data-testid="domain-managed"
        />
      </div>

      {error && !asking && (
        <Alert variant="destructive" data-testid="domain-managed-error">
          <AlertTriangle className="h-4 w-4" />
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}

      {asking === "start" && (
        <StartDialog
          org={org}
          domain={domain}
          provider={provider}
          error={error}
          saving={manage.isPending}
          onConfirm={() => void save(true)}
          onClose={() => setAsking(undefined)}
        />
      )}
      <ConfirmDialog
        open={asking === "stop"}
        title={t("domains.managed.stopTitle", { domain: domain.domain })}
        description={t("domains.managed.stopDescription")}
        action={t("domains.managed.stop")}
        testId="domain-unmanage-dialog"
        onConfirm={() => void save(false)}
        onClose={() => setAsking(undefined)}
      />
    </div>
  );
}

function StartDialog({
  org,
  domain,
  provider,
  error,
  saving,
  onConfirm,
  onClose,
}: {
  org: string;
  domain: OrgDomain;
  provider: string;
  error?: string;
  saving: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation(["identityProvider", "common"]);
  const { data: accounts, error: failed } = useOrgDomainAccounts(org, domain.uid);
  const problem = error ?? (failed ? errorText(failed) : undefined);

  return (
    <AlertDialog open onOpenChange={(open) => !open && onClose()}>
      <AlertDialogContent data-testid="domain-manage-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words">
            {t("domains.managed.startTitle", { domain: domain.domain })}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t("domains.managed.startDescription", { provider })}
          </AlertDialogDescription>
        </AlertDialogHeader>

        {problem && (
          <Alert variant="destructive" data-testid="domain-manage-problem">
            <AlertTriangle className="h-4 w-4" />
            <AlertDescription>{problem}</AlertDescription>
          </Alert>
        )}
        {accounts ? (
          <Concerned accounts={accounts} provider={provider} />
        ) : (
          !failed && <Loader2 className="mx-auto h-5 w-5 animate-spin text-muted-foreground" />
        )}

        <AlertDialogFooter>
          <AlertDialogCancel data-testid="domain-manage-dialog-cancel">
            {t("common:cancel")}
          </AlertDialogCancel>
          {/* Not an AlertDialogAction: a refusal is shown in the dialog. */}
          <Button
            onClick={onConfirm}
            disabled={!accounts || saving}
            data-testid="domain-manage-dialog-confirm"
          >
            {saving && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {t("domains.managed.start")}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** Who the change concerns, first the members who would be locked out. */
function Concerned({ accounts, provider }: { accounts: OrgDomainAccounts; provider: string }) {
  const { t } = useTranslation(["identityProvider", "org"]);
  const warnings = [
    accounts.data.some((account) => !account.signedInAt) &&
      t("domains.managed.neverWarning", { provider }),
    accounts.ownersWithSsoFallback === 0 && t("org:settings.requireSso.noFallback"),
  ].filter((warning) => typeof warning === "string");

  return (
    <div className="min-w-0 space-y-3 text-sm">
      {accounts.data.length > 0 && (
        <div className="space-y-2">
          <p className="font-medium">
            {t("domains.managed.members", { total: accounts.data.length })}
          </p>
          <ul
            className="max-h-56 divide-y overflow-y-auto rounded-md border"
            data-testid="domain-manage-members"
          >
            {accounts.data.map((account) => (
              <li
                key={account.userUid}
                className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3 py-2"
              >
                <span className="min-w-0 break-all">{account.email}</span>
                {!account.signedInAt && (
                  <Badge variant="warning" data-testid="domain-manage-never">
                    {t("domains.managed.never")}
                  </Badge>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
      {accounts.others > 0 && (
        <p data-testid="domain-manage-others">
          {t("domains.managed.others", { total: accounts.others })}
        </p>
      )}
      {warnings.map((warning) => (
        <p
          key={warning}
          className="flex items-start gap-2 text-amber-700 dark:text-amber-400"
          data-testid="domain-manage-warning"
        >
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          {warning}
        </p>
      ))}
    </div>
  );
}
