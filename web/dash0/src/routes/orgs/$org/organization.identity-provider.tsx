import { createFileRoute } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { useOrgSettings } from "@/api/hooks";
import { ConnectionCard } from "@/components/identity-provider/connection-card";
import { DomainsCard } from "@/components/identity-provider/domains-card";
import { JoiningCard } from "@/components/identity-provider/joining-card";
import { RefusalsCard } from "@/components/identity-provider/refusals-card";
import { DocsLink } from "@/components/shared/docs-link";
import { RequireSsoCard } from "@/components/shared/require-sso-card";
import { ScimCard } from "@/components/shared/scim-card";
import { useAuth } from "@/contexts/AuthContext";
import { useDocumentTitle } from "@/lib/use-document-title";

export const Route = createFileRoute("/orgs/$org/organization/identity-provider")({
  // Where a test sign-in comes back (server/internal/handlers/sso/flow.go).
  validateSearch: (search: Record<string, unknown>): { test?: string } => ({
    test: typeof search.test === "string" && search.test ? search.test : undefined,
  }),
  component: IdentityProviderPage,
});

/**
 * Everything about the identity provider of the organization, in the order it
 * is set up (spec 2026-12-31-01). Admins can require it; the rest is for owners.
 */
function IdentityProviderPage() {
  const { t } = useTranslation(["identityProvider", "nav"]);
  const { org } = Route.useParams();
  const { test } = Route.useSearch();
  const { user } = useAuth();
  const { data: settings } = useOrgSettings(org);
  useDocumentTitle(t("nav:identityProvider"));

  const owner = !!user?.isOwner;

  return (
    <div className="max-w-3xl space-y-6">
      <p className="text-sm text-muted-foreground">
        {t("intro")}{" "}
        <DocsLink
          href="https://docs.solidping.io/configuration/identity-provider"
          testId="identity-provider-docs-link"
        />
      </p>

      {owner ? (
        <>
          <DomainsCard org={org} />
          <ConnectionCard scope={{ org }} testUid={test} />
          <JoiningCard org={org} />
        </>
      ) : (
        <p className="text-sm" data-testid="identity-provider-owner-only">
          {t("ownerOnly")}
        </p>
      )}

      <RequireSsoCard org={org} settings={settings} />
      {owner && <ScimCard org={org} />}
      {owner && <RefusalsCard scope={{ org }} />}
    </div>
  );
}
