import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ApiError } from "@/api/client";
import { useCreateScimToken, useDisconnectScim, useScimConnection } from "@/api/hooks";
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
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { formatRelativeTime } from "@/lib/time-ago";

/**
 * "User provisioning (SCIM)" (spec 2026-12-30-03): an owner gives the address
 * and a token to the identity provider, which then manages members and teams.
 * The token is shown once and kept out of session replay. Hidden where the
 * server does not offer SCIM.
 */
export function ScimCard({ org }: { org: string }) {
  const { t } = useTranslation("org");
  const { t: tc } = useTranslation("common");
  const { data: connection } = useScimConnection(org);
  const createToken = useCreateScimToken(org);
  const disconnect = useDisconnectScim(org);
  const [token, setToken] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<"rotate" | "disconnect" | null>(null);

  if (!connection?.available) return null;

  const fail = (err: unknown) =>
    toast.error(err instanceof ApiError ? err.message : t("settings.scim.failed"));

  const onCreate = async () => {
    try {
      setToken((await createToken.mutateAsync()).token);
    } catch (err) {
      fail(err);
    }
  };

  const onDisconnect = async () => {
    try {
      await disconnect.mutateAsync();
      setToken(null);
      toast.success(t("settings.scim.disconnected"));
    } catch (err) {
      fail(err);
    }
  };

  const onConfirm = () => {
    const action = confirming === "disconnect" ? onDisconnect : onCreate;
    setConfirming(null);
    void action();
  };

  return (
    <Card className="mt-6" data-testid="scim-card">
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
          </div>
        )}

        {token && (
          <Alert data-testid="scim-token">
            <AlertDescription className="space-y-2">
              <p>{t("settings.scim.copyOnce")}</p>
              <CopyableCode code={token} secret data-testid="scim-token-value" />
              <Button
                variant="outline"
                size="sm"
                onClick={() => setToken(null)}
                data-testid="scim-token-dismiss"
              >
                {t("settings.eventFeeds.done")}
              </Button>
            </AlertDescription>
          </Alert>
        )}

        {connection.enabled ? (
          <>
            <div className="space-y-1 text-xs text-muted-foreground">
              <p data-testid="scim-counts">
                {t("settings.scim.counts", { users: connection.users, groups: connection.groups })}
              </p>
              <p data-testid="scim-last-used">
                {t("settings.scim.lastUsed")}:{" "}
                {connection.lastUsedAt
                  ? formatRelativeTime(new Date(connection.lastUsedAt), tc)
                  : t("settings.eventFeeds.never")}
              </p>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button
                variant="outline"
                onClick={() => setConfirming("rotate")}
                disabled={createToken.isPending}
                data-testid="scim-rotate"
              >
                {t("settings.scim.rotate")}
              </Button>
              <Button
                variant="outline"
                className="text-destructive hover:text-destructive"
                onClick={() => setConfirming("disconnect")}
                disabled={disconnect.isPending}
                data-testid="scim-disconnect"
              >
                {t("settings.scim.disconnect")}
              </Button>
            </div>
          </>
        ) : (
          <Button
            onClick={() => void onCreate()}
            disabled={createToken.isPending}
            data-testid="scim-create"
          >
            {t("settings.scim.create")}
          </Button>
        )}
      </CardContent>

      <AlertDialog open={!!confirming} onOpenChange={(open) => !open && setConfirming(null)}>
        <AlertDialogContent data-testid="scim-confirm-dialog">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {confirming === "disconnect"
                ? t("settings.scim.disconnectTitle")
                : t("settings.scim.rotateTitle")}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirming === "disconnect"
                ? t("settings.scim.disconnectDescription")
                : t("settings.scim.rotateDescription")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel data-testid="scim-confirm-cancel">
              {t("settings.scim.cancel")}
            </AlertDialogCancel>
            <AlertDialogAction
              variant={confirming === "disconnect" ? "destructive" : "default"}
              onClick={onConfirm}
              data-testid="scim-confirm"
            >
              {confirming === "disconnect"
                ? t("settings.scim.disconnect")
                : t("settings.scim.rotate")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  );
}
