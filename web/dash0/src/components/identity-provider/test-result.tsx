import { useTranslation } from "react-i18next";
import { AlertCircle, AlertTriangle, Check } from "lucide-react";

import { useTestSignIn, type IdentityProviderScope } from "@/api/identity-provider";
import { CollapsibleCode } from "@/components/shared/copyable-code";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { reasonText } from "./messages";

/**
 * What the test sign-in that has just come back received, and what a real one
 * would do. Nothing once the server has forgotten it.
 */
export function TestResult({ scope, uid }: { scope: IdentityProviderScope; uid: string }) {
  const { t } = useTranslation(["identityProvider", "org"]);
  const { data: test } = useTestSignIn(scope, uid);

  if (!test) return null;

  if (test.status === "pending") {
    return (
      <Alert data-testid="test-result" data-status="pending">
        <AlertTriangle className="h-4 w-4" />
        <AlertDescription>{t("test.unfinished")}</AlertDescription>
      </Alert>
    );
  }

  const failed = test.status === "failed";
  const title = failed ? "test.failed" : test.reason ? "test.refused" : "test.passed";
  const Icon = failed ? AlertCircle : test.reason ? AlertTriangle : Check;
  const lines = [
    test.reason && reasonText(test.reason),
    test.account && t(`test.account.${test.account}`, { email: test.email }),
    test.cleaned && t("test.cleaned"),
    test.membership &&
      t(`test.membership.${test.membership}`, {
        role: test.role ? t(`org:members.role.${test.role}`) : "",
      }),
    ...(test.roles ?? []).map((role) => t(`test.roles.${role}`)),
  ].filter(Boolean);

  return (
    <Alert
      variant={failed ? "destructive" : "default"}
      data-testid="test-result"
      data-status={test.reason && !failed ? "refused" : test.status}
    >
      <Icon className="h-4 w-4" />
      <AlertTitle>{t(title)}</AlertTitle>
      <AlertDescription className="space-y-2">
        {lines.map((line) => (
          <p key={line as string}>{line}</p>
        ))}
        {test.detail && <p className="break-words font-mono text-xs">{test.detail}</p>}
        {test.claims && (
          <CollapsibleCode
            label={t("test.claims")}
            value={JSON.stringify(test.claims, null, 2)}
            data-testid="test-claims"
          />
        )}
      </AlertDescription>
    </Alert>
  );
}
