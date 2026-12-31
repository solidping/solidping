import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import {
  useCreateScimToken,
  useDisconnectScim,
  useRevokeScimToken,
  useScimConnection,
  type CreatedScimToken,
  type ScimToken,
} from "@/api/hooks";
import { CopyableCode } from "@/components/shared/copyable-code";
import { DocsLink } from "@/components/shared/docs-link";
import { Alert, AlertDescription } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { formatRelativeTime } from "@/lib/time-ago";
import { TOKEN_EXPIRY_OPTIONS } from "@/lib/token-expiry";

/**
 * "User provisioning (SCIM)" (spec 2026-12-30-03): an owner gives the address
 * and a token to the identity provider, which then manages members and teams.
 * Several tokens can live together, so that one is replaced without a cut: the
 * new one is given to the identity provider before the old one is revoked. A
 * token is shown once and kept out of session replay. On the hosted service, it
 * needs a verified domain: without one, a connection only takes access away.
 */
export function ScimCard({ org }: { org: string }) {
  const { t } = useTranslation("org");
  const { t: ta } = useTranslation("account");
  const { data: connection } = useScimConnection(org);
  const revokeToken = useRevokeScimToken(org);
  const disconnect = useDisconnectScim(org);
  const [created, setCreated] = useState<CreatedScimToken | null>(null);
  // What the dialog asks about: one token, or the whole connection.
  const [confirming, setConfirming] = useState<ScimToken | "disconnect" | null>(null);

  if (!connection) return null;

  const fail = (err: unknown) =>
    toast.error(err instanceof ApiError ? err.message : t("settings.scim.failed"));

  const onDisconnect = async () => {
    try {
      await disconnect.mutateAsync();
      setCreated(null);
      toast.success(t("settings.scim.disconnected"));
    } catch (err) {
      fail(err);
    }
  };

  const onRevoke = async (token: ScimToken) => {
    try {
      await revokeToken.mutateAsync(token.uid);
      if (created?.uid === token.uid) setCreated(null);
      toast.success(ta("tokens.revoked"));
    } catch (err) {
      fail(err);
    }
  };

  const onConfirm = () => {
    if (!confirming) return;
    setConfirming(null);
    void (confirming === "disconnect" ? onDisconnect() : onRevoke(confirming));
  };

  return (
    <Card data-testid="scim-card">
      <CardHeader>
        <CardTitle>{t("settings.scim.title")}</CardTitle>
        <CardDescription>
          {t("settings.scim.description")}{" "}
          <DocsLink href="https://docs.solidping.io/configuration/scim" testId="scim-docs-link" />
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {connection.enabled && (
          <div className="space-y-2">
            <p className="text-sm font-medium">{t("settings.scim.baseUrl")}</p>
            <CopyableCode code={connection.baseUrl} data-testid="scim-base-url" />
            <p className="text-xs text-muted-foreground" data-testid="scim-counts">
              {t("settings.scim.counts", { users: connection.users, groups: connection.groups })}
            </p>
          </div>
        )}

        {created && (
          <Alert data-testid="scim-token">
            <AlertDescription className="space-y-2">
              <p>{t("settings.scim.copyOnce")}</p>
              <CopyableCode code={created.token} secret data-testid="scim-token-value" />
              <Button
                variant="outline"
                size="sm"
                onClick={() => setCreated(null)}
                data-testid="scim-token-dismiss"
              >
                {ta("tokens.done")}
              </Button>
            </AlertDescription>
          </Alert>
        )}

        {connection.tokens.length > 0 && (
          <ul className="divide-y rounded-md border" data-testid="scim-tokens">
            {connection.tokens.map((token) => (
              <ScimTokenRow
                key={token.uid}
                token={token}
                onRevoke={() => setConfirming(token)}
                disabled={revokeToken.isPending}
              />
            ))}
          </ul>
        )}

        {connection.enabled && connection.available && connection.tokens.length === 0 && (
          <p className="text-sm text-muted-foreground" data-testid="scim-no-token">
            {t("settings.scim.noToken")}
          </p>
        )}

        {connection.available ? (
          <ScimTokenForm org={org} onCreated={setCreated} onError={fail} />
        ) : (
          <p className="text-sm" data-testid="scim-needs-domain">
            {t(connection.enabled ? "settings.scim.domainLost" : "settings.scim.needsDomain")}
          </p>
        )}

        {connection.enabled && (
          <Button
            variant="outline"
            className="text-destructive hover:text-destructive"
            onClick={() => setConfirming("disconnect")}
            disabled={disconnect.isPending}
            data-testid="scim-disconnect"
          >
            {t("settings.scim.disconnect")}
          </Button>
        )}
      </CardContent>

      <AlertDialog open={!!confirming} onOpenChange={(open) => !open && setConfirming(null)}>
        <AlertDialogContent data-testid="scim-confirm-dialog">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirming === "disconnect"
                ? t("settings.scim.disconnectTitle")
                : ta("tokens.revokeTitle")}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirming === "disconnect"
                ? t("settings.scim.disconnectDescription")
                : ta("tokens.revokeDescription")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel data-testid="scim-confirm-cancel">
              {t("settings.scim.cancel")}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={onConfirm}
              data-testid="scim-confirm"
            >
              {confirming === "disconnect" ? t("settings.scim.disconnect") : ta("tokens.revoke")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  );
}

/** One token: its name, when it ends and when it was last used. */
function ScimTokenRow({
  token,
  onRevoke,
  disabled,
}: {
  token: ScimToken;
  onRevoke: () => void;
  disabled: boolean;
}) {
  const { t } = useTranslation("account");
  const { t: tc } = useTranslation("common");
  const { i18n } = useTranslation();
  const expiry = token.expiresAt ? new Date(token.expiresAt) : null;
  const expired = expiry !== null && expiry <= new Date();

  return (
    <li
      className="flex flex-wrap items-center justify-between gap-2 p-3"
      data-testid="scim-token-row"
    >
      <div className="min-w-0 space-y-1">
        <p className="flex flex-wrap items-center gap-2 font-medium">
          <span className="break-all" data-testid="scim-token-name">
            {token.name}
          </span>
          {expired && (
            <Badge variant="destructive" data-testid="scim-token-expired">
              {t("tokens.expired")}
            </Badge>
          )}
        </p>
        <p className="text-xs text-muted-foreground" data-testid="scim-token-expiry">
          {expiry
            ? `${t("tokens.expiresAt")}: ${expiry.toLocaleDateString(i18n.language)}`
            : t("tokens.expiryNone")}
        </p>
        <p className="text-xs text-muted-foreground" data-testid="scim-token-last-used">
          {t("tokens.lastUsed")}:{" "}
          {token.lastUsedAt
            ? formatRelativeTime(new Date(token.lastUsedAt), tc)
            : t("tokens.never")}
        </p>
      </div>
      <Button
        variant="outline"
        size="sm"
        onClick={onRevoke}
        disabled={disabled}
        data-testid="scim-token-revoke"
      >
        {t("tokens.revoke")}
      </Button>
    </li>
  );
}

/** Names a new token and says when it ends. */
function ScimTokenForm({
  org,
  onCreated,
  onError,
}: {
  org: string;
  onCreated: (token: CreatedScimToken) => void;
  onError: (err: unknown) => void;
}) {
  const { t } = useTranslation("org");
  const { t: ta } = useTranslation("account");
  const createToken = useCreateScimToken(org);
  const [name, setName] = useState("");
  const [expiryDays, setExpiryDays] = useState("none");

  const onSubmit = async () => {
    let expiresAt: string | undefined;
    if (expiryDays !== "none") {
      const date = new Date();
      date.setDate(date.getDate() + parseInt(expiryDays, 10));
      expiresAt = date.toISOString();
    }
    try {
      onCreated(await createToken.mutateAsync({ name: name.trim(), expiresAt }));
      setName("");
      setExpiryDays("none");
    } catch (err) {
      onError(err);
    }
  };

  return (
    <form
      className="flex flex-col gap-3 sm:flex-row sm:items-end"
      data-testid="scim-token-form"
      onSubmit={(event) => {
        event.preventDefault();
        void onSubmit();
      }}
    >
      <div className="flex flex-col gap-2">
        <Label htmlFor="scim-name">{ta("tokens.tokenName")}</Label>
        <Input
          id="scim-name"
          value={name}
          maxLength={100}
          onChange={(event) => setName(event.target.value)}
          className="w-full sm:w-64"
          data-testid="scim-name-input"
        />
      </div>
      {/* gap, not space-y: in a form Radix adds a hidden native select, which
          would leave a margin under the trigger. */}
      <div className="flex flex-col gap-2">
        <Label htmlFor="scim-token-expiry">{ta("tokens.expiration")}</Label>
        <Select value={expiryDays} onValueChange={setExpiryDays}>
          <SelectTrigger
            id="scim-token-expiry"
            className="w-full sm:w-44"
            data-testid="scim-token-expiry-select"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {TOKEN_EXPIRY_OPTIONS.map((option) => (
              <SelectItem key={option.value} value={option.value}>
                {ta(option.labelKey)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <Button
        type="submit"
        disabled={!name.trim() || createToken.isPending}
        data-testid="scim-create"
      >
        {t("settings.scim.create")}
      </Button>
    </form>
  );
}
