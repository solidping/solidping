import { Link, Navigate, createFileRoute } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { Loader2, ShieldCheck } from "lucide-react";
import { useDocumentTitle } from "@/lib/use-document-title";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { AuthSplitLayout } from "@/components/layout/auth-split-layout";
import { ProviderIcon } from "@/components/auth/provider-icon";
import { getToken, safeReturnTo } from "@/api/client";
import { useAuth } from "@/contexts/AuthContext";
import { DASH_BASE } from "@/lib/base-path";
import { startOAuthLogin } from "@/lib/login-destination";

export const Route = createFileRoute("/sso-required")({
  validateSearch: (search: Record<string, unknown>): { org?: string; returnTo?: string } => ({
    org: typeof search.org === "string" && search.org ? search.org : undefined,
    returnTo: safeReturnTo(typeof search.returnTo === "string" ? search.returnTo : undefined),
  }),
  component: SSORequiredPage,
});

function openLoginForm(org?: string, returnTo?: string): void {
  const basepath = import.meta.env.VITE_BASE_URL || "";
  const query = returnTo ? `?${new URLSearchParams({ returnTo }).toString()}` : "";
  const page = org ? `/orgs/${encodeURIComponent(org)}/login` : "/login";
  window.location.href = `${basepath}${page}${query}`;
}

/**
 * The screen of a session refused by an org that requires single sign-on (spec
 * 2026-12-30-02), or by the org that manages the account (spec 2026-12-31-01). AuthContext routes here on a login response or an /auth/me
 * restore carrying `ssoRequired`, and `api/client.ts` on a 403 / SSO_REQUIRED.
 *
 * In the first case the session stays valid for the user's other orgs, which are
 * linked. In the second it opens nothing, whatever the org. LDAP and
 * the owners' fallback go through the login form, so they sign out first: the
 * login page sends a signed-in visitor back to the org.
 */
function SSORequiredPage() {
  const { t } = useTranslation("auth");
  const { user, organizations, sessionOrganization, isLoading, logout } = useAuth();
  const { org, returnTo } = Route.useSearch();
  useDocumentTitle(t("ssoRequired.title"));

  const manager = user?.managedBy?.refused ? user.managedBy : undefined;

  if (!getToken() || (!org && !isLoading && !manager)) {
    return <Navigate to="/login" search={{ returnTo }} />;
  }

  const toLoginForm = async () => {
    await logout();
    openLoginForm(org, returnTo);
  };

  // The list describes the org of the session: another org's providers are not
  // known here, and its login page offers them.
  const providers =
    manager || sessionOrganization?.slug === org ? (user?.ssoRequired ?? []) : [];
  const orgName = organizations.find((o) => o.slug === org)?.name || org;
  const otherOrgs = manager ? [] : organizations.filter((o) => o.slug !== org);

  return (
    <AuthSplitLayout>
      <Card className="w-full max-w-md border-t-4 border-t-brand" data-testid="sso-required">
        <CardHeader className="text-center">
          <div className="mb-4 flex justify-center">
            <ShieldCheck className="h-12 w-12 text-brand" />
          </div>
          <CardTitle className="text-2xl" asChild>
            <h1>{t("ssoRequired.title")}</h1>
          </CardTitle>
          <CardDescription data-testid="sso-required-subtitle">
            {manager
              ? t("ssoRequired.managed", {
                  organization: manager.organization,
                  domain: manager.domain,
                })
              : t("ssoRequired.subtitle", { org: orgName })}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-6">
          {isLoading ? (
            <div className="flex justify-center">
              <Loader2 className="h-5 w-5 animate-spin text-muted-foreground" />
            </div>
          ) : (
            <div className="space-y-2">
              {providers.map((provider) => (
                <Button
                  key={provider.type}
                  className="w-full"
                  onClick={() =>
                    provider.type === "ldap"
                      ? void toLoginForm()
                      : startOAuthLogin({
                          org: org ?? "",
                          providerType: provider.type,
                          loginUrl: provider.loginUrl,
                          returnTo: returnTo ?? (org ? undefined : `${DASH_BASE}/`),
                        })
                  }
                  data-testid={`sso-required-${provider.type}`}
                >
                  <ProviderIcon type={provider.type} className="mr-2 h-4 w-4" />
                  {t("ssoRequired.continueWith", { provider: provider.name })}
                </Button>
              ))}
              {providers.length === 0 && (
                <Button
                  className="w-full"
                  onClick={() => void toLoginForm()}
                  data-testid="sso-required-sign-in"
                >
                  {t("ssoRequired.signInAgain")}
                </Button>
              )}
            </div>
          )}

          {otherOrgs.length > 0 && (
            <div className="space-y-2">
              <p className="text-sm font-medium">{t("ssoRequired.otherOrgs")}</p>
              <ul className="space-y-1">
                {otherOrgs.map((other) => (
                  <li key={other.slug}>
                    <Link
                      to="/orgs/$org"
                      params={{ org: other.slug }}
                      className="block rounded-md border px-3 py-2 text-sm hover:bg-accent"
                      data-testid={`sso-required-org-${other.slug}`}
                    >
                      {other.name || other.slug}
                    </Link>
                  </li>
                ))}
              </ul>
            </div>
          )}

          <div className="space-y-2 text-center text-sm text-muted-foreground">
            <p>{t("ssoRequired.ownerHint")}</p>
            <button
              type="button"
              onClick={() => void toLoginForm()}
              className="underline underline-offset-4"
              data-testid="sso-required-other-way"
            >
              {t("ssoRequired.otherWay")}
            </button>
          </div>
        </CardContent>
      </Card>
    </AuthSplitLayout>
  );
}
