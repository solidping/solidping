import { createFileRoute } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { ConnectionCard } from "@/components/identity-provider/connection-card";
import { RefusalsCard } from "@/components/identity-provider/refusals-card";
import { DocsLink } from "@/components/shared/docs-link";

export const Route = createFileRoute("/orgs/$org/server/identity-provider")({
  // Where a test sign-in comes back (server/internal/handlers/sso/server.go).
  validateSearch: (search: Record<string, unknown>): { test?: string } => ({
    test: typeof search.test === "string" && search.test ? search.test : undefined,
  }),
  component: ServerIdentityProviderPage,
});

/** The identity provider of the whole server: the same connection, without an organization. */
function ServerIdentityProviderPage() {
  const { t } = useTranslation("identityProvider");
  const { org } = Route.useParams();
  const { test } = Route.useSearch();
  const scope = { org, server: true };

  return (
    <div className="max-w-3xl space-y-6">
      <p className="text-sm text-muted-foreground">
        {t("serverIntro")}{" "}
        <DocsLink
          href="https://docs.solidping.io/configuration/identity-provider"
          testId="identity-provider-docs-link"
        />
      </p>
      <ConnectionCard scope={scope} testUid={test} />
      <RefusalsCard scope={scope} />
    </div>
  );
}
