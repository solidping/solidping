import { useEffect, useRef, useState } from "react";
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { useDocumentTitle } from "@/lib/use-document-title";
import { requiredProvider } from "@/lib/oauth-error";
import { useAuth } from "@/contexts/AuthContext";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { AlertCircle, CheckCircle2, KeyRound, Loader2 } from "lucide-react";
import { AuthSplitLayout } from "@/components/layout/auth-split-layout";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { PasswordInput } from "@/components/ui/password-input";
import { ApiError, type SSOProvider } from "@/api/client";
import { useConfirmRegistration } from "@/api/hooks";
import { ProviderSignIn } from "@/components/auth/provider-sign-in";
import {
  applyConfirmRegistrationHandoff,
  ConfirmRegistrationSessionError,
} from "@/lib/confirm-registration-handoff";
import { lastOrgOrDefault } from "@/lib/session-org";

export const Route = createFileRoute("/confirm-registration/$token")({
  component: ConfirmRegistrationPage,
});

function ConfirmRegistrationPage() {
  const { t } = useTranslation("auth");
  const { token } = Route.useParams();
  const navigate = useNavigate();
  const { refreshUser } = useAuth();
  const confirmRegistration = useConfirmRegistration();
  const [error, setError] = useState<string | null>(null);
  // The domain of the address became managed since the sign-up.
  const [requiredSso, setRequiredSso] = useState<SSOProvider>();
  const [confirmed, setConfirmed] = useState(false);
  // Set only for ConfirmRegistrationSessionError: the account WAS created,
  // just no session came back, so the error state should point the user to
  // log in rather than imply confirmation itself failed (spec
  // 2026-08-29-06).
  const [accountCreatedNoSession, setAccountCreatedNoSession] = useState(false);
  // The server does not recognize the browser of the sign-up, so it wants the
  // password chosen there: anybody can sign up with this address, and opening
  // the link must not give them the account (spec 2026-12-31-05).
  const [passwordStep, setPasswordStep] = useState<"off" | "ask" | "locked">("off");
  const [password, setPassword] = useState("");
  const [passwordError, setPasswordError] = useState<string | null>(null);
  const askPassword = passwordStep !== "off" && !error && !confirmed;
  // Keep the tab title in step with the card's title.
  useDocumentTitle(
    error
      ? (accountCreatedNoSession ? t("confirm.sessionFailed") : t("confirm.failed"))
      : confirmed
        ? t("confirm.confirmed")
        : askPassword
          ? t("confirm.passwordTitle")
          : t("confirm.verifying"),
  );
  // Guards against StrictMode's dev double-invoke of this effect (mount →
  // cleanup → remount, synchronously, before `confirmRegistration.isPending`
  // has had a chance to flip): a `useState`-derived guard is not enough
  // because the second invocation reads the pre-mutation state, so it fires
  // the one-shot confirm-registration token twice and the retry lands on
  // "confirmation failed" even though the first call already succeeded. A
  // ref set synchronously on the first run — and persisted across the
  // remount, unlike state — closes that window. Keyed by token so a real
  // navigation to a different token still fires.
  const firedTokenRef = useRef<string | null>(null);

  const confirm = (chosenPassword?: string) =>
    confirmRegistration
      .mutateAsync({ token, password: chosenPassword })
      .then((data) => {
        const target = applyConfirmRegistrationHandoff(data);
        setConfirmed(true);
        // The auth context validated an empty session when this page
        // mounted: have it adopt the new one, or an org landing (a personal
        // org, spec 2026-10-30-04, or an auto-joined org) bounces to login.
        const adopted = refreshUser().catch(() => {});
        setTimeout(() => {
          void adopted.then(() => navigate(target));
        }, 1500);
      })
      .catch((err) => {
        const refusal = err instanceof ApiError ? err : undefined;
        const provider = requiredProvider(err);
        if (err instanceof ConfirmRegistrationSessionError) {
          setAccountCreatedNoSession(true);
          setError(t("confirm.sessionFailedMessage"));
        } else if (provider) {
          // No password confirms this sign-up any more, typed here or not.
          setRequiredSso(provider);
          setError(err.message || t("confirm.failedMessage"));
        } else if (refusal?.code === "REGISTRATION_PASSWORD_REQUIRED") {
          setPasswordStep("ask");
          setPassword("");
          setPasswordError(chosenPassword ? t("confirm.passwordWrong") : null);
        } else if (chosenPassword && refusal?.status === 429 && !refusal.retryAfter) {
          // No Retry-After: not the server's request limit, but the attempts
          // of this sign-up, which never come back.
          setPasswordStep("locked");
          setPasswordError(t("confirm.passwordLocked"));
        } else if (chosenPassword && refusal?.status !== 410 && refusal?.status !== 409) {
          // The link is still good: keep the form.
          setPasswordError(err.message || t("confirm.failedMessage"));
        } else {
          setError(err.message || t("confirm.failedMessage"));
        }
      });

  useEffect(() => {
    if (!token || firedTokenRef.current === token) return;
    firedTokenRef.current = token;
    void confirm();
  }, [token]); // eslint-disable-line react-hooks/exhaustive-deps

  const handlePasswordSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setPasswordError(null);
    void confirm(password);
  };

  return (
    <AuthSplitLayout>
      <Card className="w-full max-w-md border-t-4 border-t-brand">
        <CardHeader className="text-center">
          {error ? (
            <>
              <div className="flex justify-center mb-4">
                {accountCreatedNoSession ? (
                  <CheckCircle2 className="h-12 w-12 text-status-warning" />
                ) : (
                  <AlertCircle className="h-12 w-12 text-destructive" />
                )}
              </div>
              <CardTitle className="text-2xl">
                {accountCreatedNoSession ? t("confirm.sessionFailed") : t("confirm.failed")}
              </CardTitle>
            </>
          ) : confirmed ? (
            <>
              <div className="flex justify-center mb-4">
                <CheckCircle2 className="h-12 w-12 text-green-500" />
              </div>
              <CardTitle className="text-2xl">{t("confirm.confirmed")}</CardTitle>
            </>
          ) : askPassword ? (
            <>
              <div className="flex justify-center mb-4">
                <KeyRound className="h-12 w-12 text-primary" />
              </div>
              <CardTitle className="text-2xl" asChild>
                <h1>{t("confirm.passwordTitle")}</h1>
              </CardTitle>
            </>
          ) : (
            <>
              <div className="flex justify-center mb-4">
                <Loader2 className="h-12 w-12 animate-spin text-primary" />
              </div>
              <CardTitle className="text-2xl">{t("confirm.confirming")}</CardTitle>
            </>
          )}
        </CardHeader>
        <CardContent className="text-center">
          {requiredSso ? (
            <ProviderSignIn provider={requiredSso} />
          ) : error && (
            <div className="space-y-4">
              <Alert variant={accountCreatedNoSession ? "warning" : "destructive"}>
                <AlertCircle className="h-4 w-4" />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
              {accountCreatedNoSession && (
                <Link
                  to="/login"
                  search={{ returnTo: undefined }}
                  className="text-primary underline underline-offset-4 hover:underline text-sm"
                  data-testid="confirm-sign-in-link"
                >
                  {t("signIn")}
                </Link>
              )}
            </div>
          )}
          {confirmed && (
            <p className="text-muted-foreground">{t("confirm.redirecting")}</p>
          )}
          {askPassword && (
            <div className="space-y-6 text-left">
              {passwordError && (
                <Alert variant="destructive" data-testid="confirm-password-error">
                  <AlertCircle className="h-4 w-4" />
                  <AlertDescription>{passwordError}</AlertDescription>
                </Alert>
              )}
              {passwordStep === "ask" && (
                <form
                  onSubmit={handlePasswordSubmit}
                  className="space-y-4"
                  data-testid="confirm-password-form"
                >
                  <p className="text-sm text-muted-foreground">{t("confirm.passwordIntro")}</p>
                  <div className="space-y-2">
                    <Label htmlFor="password">{t("confirm.passwordLabel")}</Label>
                    <PasswordInput
                      id="password"
                      autoComplete="current-password"
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      required
                      disabled={confirmRegistration.isPending}
                      data-testid="confirm-password-input"
                    />
                  </div>
                  <Button
                    type="submit"
                    className="w-full"
                    disabled={confirmRegistration.isPending}
                    data-testid="confirm-password-submit"
                  >
                    {confirmRegistration.isPending && (
                      <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                    )}
                    {t("confirm.passwordSubmit")}
                  </Button>
                </form>
              )}
              <div className="space-y-3 border-t pt-4">
                <p className="text-sm text-muted-foreground" data-testid="confirm-not-yours">
                  {t("confirm.passwordNotYours")}
                </p>
                <Button asChild variant="outline" className="w-full" data-testid="confirm-sign-up-again">
                  <Link
                    to="/orgs/$org/register"
                    params={{ org: lastOrgOrDefault() }}
                    data-testid="confirm-sign-up-again"
                  >
                    {t("confirm.signUpAgain")}
                  </Link>
                </Button>
              </div>
            </div>
          )}
          {!error && !confirmed && !askPassword && (
            <p className="text-muted-foreground">{t("confirm.verifying")}</p>
          )}
        </CardContent>
      </Card>
    </AuthSplitLayout>
  );
}
