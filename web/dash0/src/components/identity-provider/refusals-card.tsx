import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  useIdentityProvider,
  useRefusedSignIns,
  useResolveRefusal,
  type IdentityProviderScope,
  type RefusedSignIn,
} from "@/api/identity-provider";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { TimeAgo } from "@/components/ui/time-ago";
import { errorText, reasonText } from "./messages";

const DECISIONS = [
  { decision: "same_person", title: "refusals.samePerson", help: "refusals.samePersonHelp" },
  { decision: "new_person", title: "refusals.newPerson", help: "refusals.newPersonHelp" },
] as const;

/** The last sign-ins the connection refused, with the reason the person never sees. */
export function RefusalsCard({ scope }: { scope: IdentityProviderScope }) {
  const { t } = useTranslation("identityProvider");
  const { data: connection } = useIdentityProvider(scope);
  const { data: refusals } = useRefusedSignIns(scope, !!connection);
  const resolve = useResolveRefusal(scope);
  const [deciding, setDeciding] = useState<RefusedSignIn | null>(null);

  if (!connection || !refusals) return null;

  const onDecide = async (uid: string, decision: "same_person" | "new_person") => {
    setDeciding(null);
    try {
      await resolve.mutateAsync({ uid, decision });
      toast.success(t("refusals.decided"));
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  return (
    <Card data-testid="refusals-card">
      <CardHeader>
        <CardTitle>{t("refusals.title")}</CardTitle>
        <CardDescription>{t("refusals.description")}</CardDescription>
      </CardHeader>
      <CardContent>
        {refusals.length === 0 ? (
          <p className="text-sm text-muted-foreground" data-testid="refusals-empty">
            {t("refusals.empty")}
          </p>
        ) : (
          <ul className="divide-y rounded-md border">
            {refusals.map((refusal) => (
              <li
                key={refusal.uid}
                className="flex flex-wrap items-start justify-between gap-2 p-3 text-sm"
                data-testid="refusal-row"
              >
                <div className="min-w-0 space-y-1">
                  {refusal.email && <p className="break-all font-medium">{refusal.email}</p>}
                  <p data-testid="refusal-reason">{reasonText(refusal.reason)}</p>
                  {refusal.detail && (
                    <p className="break-words font-mono text-xs text-muted-foreground">
                      {refusal.detail}
                    </p>
                  )}
                  <p className="flex flex-wrap gap-x-3 text-xs text-muted-foreground">
                    <TimeAgo date={refusal.createdAt} />
                    <span>{t("refusals.reference", { reference: refusal.reference })}</span>
                  </p>
                </div>
                {refusal.reason === "OTHER_PERSON" && !scope.server && (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setDeciding(refusal)}
                    disabled={resolve.isPending}
                    data-testid="refusal-decide"
                  >
                    {t("refusals.decide")}
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </CardContent>

      <AlertDialog open={!!deciding} onOpenChange={(open) => !open && setDeciding(null)}>
        <AlertDialogContent data-testid="refusal-dialog">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t("refusals.decideTitle", { email: deciding?.email })}
            </AlertDialogTitle>
            <AlertDialogDescription>{t("refusals.decideDescription")}</AlertDialogDescription>
          </AlertDialogHeader>
          <div className="space-y-2">
            {DECISIONS.map(({ decision, title, help }) => (
              <Button
                key={decision}
                variant="outline"
                className="h-auto w-full flex-col items-start gap-1 whitespace-normal py-3 text-left"
                onClick={() => deciding && void onDecide(deciding.uid, decision)}
                data-testid={`refusal-${decision}`}
              >
                <span>{t(title)}</span>
                <span className="text-xs font-normal text-muted-foreground">{t(help)}</span>
              </Button>
            ))}
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel data-testid="refusal-cancel">{t("common:cancel")}</AlertDialogCancel>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  );
}
