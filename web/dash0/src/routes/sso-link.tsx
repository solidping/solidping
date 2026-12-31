import { useState, type ReactNode } from "react";
import { Link, createFileRoute } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { AlertCircle, Loader2, ShieldCheck } from "lucide-react";
import { ApiError } from "@/api/client";
import { confirmSSOLink, getSSOLink, type SSOLink } from "@/api/sso-link";
import { AuthSplitLayout } from "@/components/layout/auth-split-layout";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { useAuth } from "@/contexts/AuthContext";
import { resolveHandoffLanding } from "@/lib/auth-handoff";
import { DASH_BASE } from "@/lib/base-path";
import { SSO_LINK_PATH } from "@/lib/login-destination";
import { oauthErrorMessage } from "@/lib/oauth-error";
import { useSignInAgain } from "@/lib/sign-in-again";
import { useDocumentTitle } from "@/lib/use-document-title";

export const Route = createFileRoute("/sso-link")({ component: SSOLinkPage });

/**
 * Where the identity provider of an organization sends a member whose address
 * is not on its domains (spec 2026-12-31-01). The organization does not manage
 * this account, so its word is not enough: the person proves that the account
 * is theirs with the sign-in they already have, then confirms the link.
 */
function SSOLinkPage() {
  const { t } = useTranslation("auth");
  const { user, isLoading } = useAuth();
  const [linking, setLinking] = useState(false);
  const { data: link, isPending, error, refetch } = useQuery({
    queryKey: ["sso-link"],
    queryFn: getSSOLink,
    // Confirming spends the link: nothing may read it again behind the redirect.
    enabled: !linking,
    staleTime: Infinity,
    gcTime: 0,
  });
  const gone = error instanceof ApiError && error.status === 404;
  useDocumentTitle(t(gone ? "ssoLink.nothingTitle" : "ssoLink.title"));

  if (isPending || isLoading) {
    return (
      <Screen>
        <CardContent className="flex justify-center py-12">
          <Loader2 className="h-8 w-8 animate-spin text-muted-foreground" />
        </CardContent>
      </Screen>
    );
  }

  if (gone) {
    return (
      <Screen title={t("ssoLink.nothingTitle")} description={t("ssoLink.nothing")}>
        <CardContent className="text-center">
          <Link
            to={user ? "/" : "/login"}
            className="text-sm text-primary underline underline-offset-4"
            data-testid="sso-link-leave"
          >
            {user ? t("common:returnToDashboard") : t("backToLogin")}
          </Link>
        </CardContent>
      </Screen>
    );
  }

  if (!link) {
    return (
      <Screen title={t("ssoLink.title")}>
        <CardContent className="space-y-4">
          <ErrorAlert message={error?.message ?? ""} />
          <Button className="w-full" onClick={() => void refetch()} data-testid="sso-link-retry">
            {t("common:retry")}
          </Button>
        </CardContent>
      </Screen>
    );
  }

  return (
    <Screen
      title={t("ssoLink.title")}
      description={t("ssoLink.subtitle", {
        provider: link.provider,
        organization: link.organization.name,
        email: link.email,
      })}
    >
      <CardContent className="space-y-6">
        <Confirmation link={link} onLinking={setLinking} onGone={() => void refetch()} />
      </CardContent>
    </Screen>
  );
}

function Confirmation({
  link,
  onLinking,
  onGone,
}: {
  link: SSOLink;
  onLinking: (linking: boolean) => void;
  onGone: () => void;
}) {
  const { t } = useTranslation("auth");
  const { user, applyLoginResponse } = useAuth();
  const signInAgain = useSignInAgain();

  const confirm = useMutation({
    mutationFn: async () => {
      const answer = await confirmSSOLink();

      // A mobile app started the sign-in: it ends there.
      if (answer.continueUrl) {
        window.location.replace(answer.continueUrl);
        return;
      }

      if (!answer.user || !answer.accessToken) throw new Error(t("unexpectedError"));

      const applied = await applyLoginResponse({
        ...answer,
        user: answer.user,
        accessToken: answer.accessToken,
      });
      // Already on its way to another screen.
      if (applied.mustChangePassword || applied.ssoRequired || applied.twoFactorEnrollmentRequired) {
        return;
      }

      // A full load: the previous session could see more than this one.
      const landing = resolveHandoffLanding(answer, undefined, DASH_BASE);
      window.location.replace(
        "href" in landing ? landing.href : `${DASH_BASE}/orgs/${link.organization.slug}`,
      );
    },
    onMutate: () => onLinking(true),
    onError: (err) => {
      onLinking(false);
      if (err instanceof ApiError && err.status === 404) onGone();
    },
  });

  // The page stays until the browser has left, whatever the new session is.
  const busy = confirm.isPending || confirm.isSuccess;

  const wrongSession = wrongSessionText(t, link, user);
  if (wrongSession !== null && !busy) {
    return (
      <div className="space-y-4">
        <p className="text-center text-sm" data-testid="sso-link-sign-in-first">
          {wrongSession}
        </p>
        <Button
          className="w-full"
          onClick={() => void signInAgain(undefined, `${DASH_BASE}${SSO_LINK_PATH}`)}
          data-testid="sso-link-sign-in"
        >
          {t("ssoLink.signIn")}
        </Button>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      {confirm.error && <ErrorAlert message={confirmErrorText(t, confirm.error)} />}
      <p className="text-sm text-muted-foreground" data-testid="sso-link-effect">
        {t("ssoLink.effect", { provider: link.provider, organization: link.organization.name })}
      </p>
      <Button
        className="w-full"
        disabled={busy}
        onClick={() => confirm.mutate()}
        data-testid="sso-link-confirm"
      >
        {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
        {t("ssoLink.confirm")}
      </Button>
      <Button asChild variant="ghost" className="w-full" data-testid="sso-link-not-now">
        <Link to="/" data-testid="sso-link-not-now">{t("ssoLink.notNow")}</Link>
      </Button>
    </div>
  );
}

type Translate = ReturnType<typeof useTranslation<"auth">>["t"];

/**
 * What to do first when the session cannot confirm the link, null when it can:
 * nobody is signed in, it is another account, or the session itself comes from
 * the identity provider of an organization that does not manage the account.
 */
function wrongSessionText(
  t: Translate,
  link: SSOLink,
  user: ReturnType<typeof useAuth>["user"],
): string | null {
  if (!user) return t("ssoLink.signInFirst");
  if (user.email.toLowerCase() !== link.email.toLowerCase()) {
    return t("ssoLink.otherAccount", { current: user.email, email: link.email });
  }
  if (user.limitedTo) {
    return t("ssoLink.limitedSession", { current: user.limitedTo.organization });
  }

  return null;
}

function confirmErrorText(t: Translate, err: Error): string {
  // Refused meanwhile: the message is the reference to give to the owners.
  if (err instanceof ApiError && err.code === "SSO_REFUSED") {
    return oauthErrorMessage(t, err.code, err.message) ?? err.message;
  }

  return err.message;
}

function ErrorAlert({ message }: { message: string }) {
  return (
    <Alert variant="destructive" data-testid="sso-link-error">
      <AlertCircle className="h-4 w-4" />
      <AlertDescription>{message}</AlertDescription>
    </Alert>
  );
}

function Screen({
  title,
  description,
  children,
}: {
  title?: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <AuthSplitLayout>
      <Card className="w-full max-w-md border-t-4 border-t-brand" data-testid="sso-link">
        {title && (
          <CardHeader className="text-center">
            <div className="mb-4 flex justify-center">
              <ShieldCheck className="h-12 w-12 text-brand" />
            </div>
            <CardTitle className="text-2xl" asChild>
              <h1>{title}</h1>
            </CardTitle>
            {description && (
              <CardDescription data-testid="sso-link-description">{description}</CardDescription>
            )}
          </CardHeader>
        )}
        {children}
      </Card>
    </AuthSplitLayout>
  );
}
