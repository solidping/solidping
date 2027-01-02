import { Link } from "@tanstack/react-router";
import { ExternalLink } from "lucide-react";
import { useIntegrations, type IncidentDetail } from "@/api/hooks";

/**
 * The name of the alert source of an incident, with a link to its page while
 * the source exists: an old incident still names a deleted one.
 */
export function AlertSourceLink({
  org,
  source,
}: {
  org: string;
  source: NonNullable<IncidentDetail["alertSource"]>;
}) {
  const { data: integrations } = useIntegrations(org);
  const exists = integrations?.some((integration) => integration.uid === source.uid);

  if (!exists) return <span data-testid="incident-alert-source">{source.name}</span>;

  return (
    <Link
      to="/orgs/$org/integrations/$integrationUid"
      params={{ org, integrationUid: source.uid }}
      data-testid="incident-alert-source"
      className="inline-flex max-w-full items-center gap-1 text-primary hover:underline"
    >
      <span className="[overflow-wrap:anywhere]">{source.name}</span>
      <ExternalLink className="h-3 w-3 shrink-0" />
    </Link>
  );
}
