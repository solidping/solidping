import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Loader2, Trash2 } from "lucide-react";
import { toast } from "sonner";

import {
  useIdentityProvider,
  useIdentityProviderMutations,
  type IdentityProviderConnection,
  type IdentityProviderScope,
} from "@/api/identity-provider";
import { CopyableCode } from "@/components/shared/copyable-code";
import { QueryErrorView } from "@/components/shared/error-views";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { isPreset, PRESET_NAMES } from "@/lib/identity-provider";
import { ConfirmDialog } from "./confirm-dialog";
import { ConnectionForm } from "./connection-form";
import { Field } from "./field";
import { errorText, fieldProblems, type FieldProblem } from "./messages";
import { TestResult } from "./test-result";

/** What a test sign-in needs: the address to go to, then a full navigation. */
function useStartTest(scope: IdentityProviderScope) {
  const { startTest } = useIdentityProviderMutations(scope);

  return {
    isPending: startTest.isPending || startTest.isSuccess,
    start: async () => {
      const { url } = await startTest.mutateAsync();
      window.location.assign(url);
    },
  };
}

/**
 * The identity provider of an organization or of the server: nothing yet, a
 * draft that nobody signs in with, or a connection in use, possibly with
 * changes being prepared next to it.
 */
export function ConnectionCard({
  scope,
  testUid,
}: {
  scope: IdentityProviderScope;
  /** The test sign-in that has just come back. */
  testUid?: string;
}) {
  const { t } = useTranslation("identityProvider");
  const { data: connection, error, refetch } = useIdentityProvider(scope);
  const test = useStartTest(scope);
  const [editing, setEditing] = useState(false);

  if (error) return <QueryErrorView error={error} org={scope.org} onRetry={() => void refetch()} />;
  if (connection === undefined) return null;

  const blank = !!connection && !connection.settings && !connection.draft;

  return (
    <Card data-testid="connection-card">
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2">
          {t("connection.title")}
          {connection && (
            <Badge
              variant={connection.active ? "success" : "secondary"}
              data-testid="connection-status"
            >
              {t(connection.active ? "connection.active" : "connection.inactive")}
            </Badge>
          )}
          {connection?.active && connection.draft && (
            <Badge variant="warning" data-testid="connection-changes">
              {t("connection.changes")}
            </Badge>
          )}
        </CardTitle>
        <CardDescription>{t("connection.description")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-6">
        {testUid && <TestResult scope={scope} uid={testUid} />}

        {!connection ? (
          <StartForm scope={scope} />
        ) : blank || editing ? (
          <>
            <ProviderAddresses connection={connection} />
            <ConnectionForm
              scope={scope}
              connection={connection}
              onTest={test.start}
              onClose={blank ? undefined : () => setEditing(false)}
            />
          </>
        ) : (
          <Summary
            scope={scope}
            connection={connection}
            test={test}
            onEdit={() => setEditing(true)}
          />
        )}
      </CardContent>
    </Card>
  );
}

/** The provider asks for the redirect URI first, so the connection starts with a name. */
function StartForm({ scope }: { scope: IdentityProviderScope }) {
  const { t } = useTranslation("identityProvider");
  const { create } = useIdentityProviderMutations(scope);
  const [name, setName] = useState("SSO");
  const [problem, setProblem] = useState<FieldProblem>();

  const onSubmit = async () => {
    setProblem(undefined);
    try {
      await create.mutateAsync(name.trim());
    } catch (err) {
      setProblem(fieldProblems(err).name ?? { text: errorText(err) });
    }
  };

  return (
    <form
      className="max-w-md space-y-4"
      data-testid="connection-start"
      onSubmit={(event) => {
        event.preventDefault();
        void onSubmit();
      }}
    >
      <Field
        id="connection-name"
        label={t("connection.name")}
        help={t("connection.nameHelp")}
        problem={problem}
      >
        <Input
          id="connection-name"
          value={name}
          maxLength={100}
          onChange={(event) => setName(event.target.value)}
          data-testid="connection-name"
        />
      </Field>
      <Button
        type="submit"
        disabled={!name.trim() || create.isPending}
        data-testid="connection-set-up"
      >
        {t("connection.setUp")}
      </Button>
    </form>
  );
}

function ProviderAddresses({ connection }: { connection: IdentityProviderConnection }) {
  const { t } = useTranslation("identityProvider");

  return (
    <div className="space-y-3" data-testid="provider-addresses">
      <p className="text-sm font-medium">{t("connection.addresses")}</p>
      <div className="space-y-1">
        <p className="text-sm text-muted-foreground">Redirect URI</p>
        <CopyableCode code={connection.redirectUri} data-testid="redirect-uri" />
      </div>
      {connection.loginUri && (
        <div className="space-y-1">
          <p className="text-sm text-muted-foreground">Initiate login URI</p>
          <CopyableCode code={connection.loginUri} data-testid="login-uri" />
          <p className="text-xs text-muted-foreground">{t("connection.loginUriHelp")}</p>
        </div>
      )}
    </div>
  );
}

function Summary({
  scope,
  connection,
  test,
  onEdit,
}: {
  scope: IdentityProviderScope;
  connection: IdentityProviderConnection;
  test: ReturnType<typeof useStartTest>;
  onEdit: () => void;
}) {
  const { t, i18n } = useTranslation(["identityProvider", "common"]);
  const { activate, dropDraft, remove, update } = useIdentityProviderMutations(scope);
  const [deleting, setDeleting] = useState(false);
  const { draft, active } = connection;
  const settings = draft?.settings ?? connection.settings;

  if (!settings) return null;

  const run = async (action: () => Promise<unknown>, done?: string) => {
    try {
      await action();
      if (done) toast.success(done);
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  const provider =
    isPreset(settings.preset) && settings.preset !== "other"
      ? PRESET_NAMES[settings.preset]
      : t("connection.otherProvider");
  const rows: [string, string | undefined][] = [
    [t("connection.name"), connection.name],
    [t("connection.provider"), provider],
    ["Issuer", settings.issuer],
    ["Client ID", settings.clientId],
    [
      t("connection.secretExpiresOn"),
      settings.secretExpiresOn &&
        new Date(`${settings.secretExpiresOn}T00:00:00`).toLocaleDateString(i18n.language),
    ],
  ];

  return (
    <div className="space-y-4">
      {draft && (
        <p className="text-sm" data-testid="connection-draft">
          {t(draft.testedAt ? "connection.tested" : active ? "connection.draftOver" : "connection.draft")}
        </p>
      )}

      <dl className="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[max-content_minmax(0,1fr)]">
        {rows.map(
          ([label, value]) =>
            value && (
              <div key={label} className="contents">
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="break-all">{value}</dd>
              </div>
            ),
        )}
      </dl>

      {active && (
        <p className="text-sm text-muted-foreground" data-testid="linked-accounts">
          {t("connection.linkedAccounts", { total: connection.linkedAccounts })}
        </p>
      )}

      {/* Each organization decides it for its own requirement. */}
      {active && !scope.server && (
        <div className="flex items-start justify-between gap-4">
          <div className="space-y-1">
            <Label htmlFor="provider-two-factor">{t("connection.twoFactor")}</Label>
            <p id="provider-two-factor-help" className="text-sm text-muted-foreground">
              {t("connection.twoFactorHelp")}
            </p>
          </div>
          <Switch
            id="provider-two-factor"
            aria-describedby="provider-two-factor-help"
            checked={!!connection.providerTwoFactor}
            disabled={update.isPending}
            onCheckedChange={(providerTwoFactor) =>
              void run(() => update.mutateAsync({ providerTwoFactor }))
            }
            data-testid="provider-two-factor"
          />
        </div>
      )}

      <div className="flex flex-wrap gap-2">
        {draft?.testedAt && (
          <Button
            onClick={() => void run(() => activate.mutateAsync(), t("connection.activated"))}
            disabled={activate.isPending}
            data-testid="connection-activate"
          >
            {t("connection.activate")}
          </Button>
        )}
        <Button
          variant={draft && !draft.testedAt ? "default" : "outline"}
          onClick={() => void run(test.start)}
          disabled={test.isPending}
          data-testid="connection-test"
        >
          {test.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
          {t("connection.test")}
        </Button>
        <Button variant="outline" onClick={onEdit} data-testid="connection-edit">
          {t("common:edit")}
        </Button>
        {draft && active && (
          <Button
            variant="outline"
            onClick={() => void run(() => dropDraft.mutateAsync())}
            disabled={dropDraft.isPending}
            data-testid="connection-discard"
          >
            {t("connection.discard")}
          </Button>
        )}
        {/* What the environment sets can only be removed there. */}
        {!connection.environment?.includes("issuer") && (
          <Button
            variant="ghost"
            className="text-destructive hover:text-destructive"
            onClick={() => setDeleting(true)}
            disabled={remove.isPending}
            data-testid="connection-delete"
          >
            <Trash2 className="mr-2 h-4 w-4" />
            {t("common:delete")}
          </Button>
        )}
      </div>

      <ProviderAddresses connection={connection} />

      <ConfirmDialog
        open={deleting}
        title={t("connection.deleteTitle")}
        description={t(
          scope.server ? "connection.deleteDescription" : "connection.deleteOrgDescription",
        )}
        action={t("common:delete")}
        testId="connection-delete-dialog"
        onConfirm={() => {
          setDeleting(false);
          void run(() => remove.mutateAsync());
        }}
        onClose={() => setDeleting(false)}
      />
    </div>
  );
}
