import { createFileRoute } from "@tanstack/react-router";
import { SlugSubscriptionRoute } from "@/components/pages/subscription-route";

/**
 * The page a subscriber changes their subscription on (spec 2027-01-01-07).
 * The link of their emails leads here. The underscore opts the route out of
 * `$org.$slug.tsx`, which has no <Outlet/> (see `$org.$slug_.tv.tsx`).
 */
export const Route = createFileRoute("/$org/$slug_/subscription")({
  component: SlugSubscriptionRoute,
});
