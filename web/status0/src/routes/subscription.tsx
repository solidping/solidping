import { createFileRoute } from "@tanstack/react-router";
import { CustomDomainSubscriptionRoute } from "@/components/pages/subscription-route";

/** The subscription page on a custom domain, whose host names the page. */
export const Route = createFileRoute("/subscription")({
  component: CustomDomainSubscriptionRoute,
});
