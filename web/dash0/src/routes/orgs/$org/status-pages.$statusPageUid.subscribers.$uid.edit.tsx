import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  useStatusPage,
  useStatusPageSubscribers,
  useUpdateStatusPageSubscriber,
} from "@/api/hooks";
import { ApiError } from "@/api/client";
import { NotFound, QueryErrorView } from "@/components/shared/error-views";
import { SubscriberComponentsForm } from "@/components/shared/subscriber-components-form";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useDocumentTitle } from "@/lib/use-document-title";

export const Route = createFileRoute(
  "/orgs/$org/status-pages/$statusPageUid/subscribers/$uid/edit",
)({
  component: EditStatusPageSubscriberPage,
});

/** Changes the components a webhook or Slack delivery follows. */
function EditStatusPageSubscriberPage() {
  const { t } = useTranslation(["statusPages", "common", "nav"]);
  useDocumentTitle(t("subscribers.editTitle"));
  const { org, statusPageUid, uid } = Route.useParams();
  const navigate = useNavigate();
  const pageQuery = useStatusPage(org, statusPageUid, { with: "sections" });
  const listQuery = useStatusPageSubscribers(org, statusPageUid);
  const update = useUpdateStatusPageSubscriber(org, statusPageUid, uid);

  // The list is a card of the status page's own edit page.
  const back = {
    to: "/orgs/$org/status-pages/$statusPageUid/edit",
    params: { org, statusPageUid },
    replace: true,
  } as const;

  const error = pageQuery.error ?? listQuery.error;
  if (error) {
    return (
      <QueryErrorView
        error={error}
        org={org}
        resource={t("common:resources.statusPage")}
        backTo="/orgs/$org/status-pages"
        backLabel={t("common:backToList", { list: t("nav:statusPages") })}
        onRetry={() => {
          pageQuery.refetch();
          listQuery.refetch();
        }}
      />
    );
  }

  if (!pageQuery.data || !listQuery.data) {
    return (
      <div className="space-y-6 max-w-2xl">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-64 rounded-lg" />
      </div>
    );
  }

  // An email subscription is only changed by its subscriber.
  const subscriber = listQuery.data.subscribers.find(
    (sub) => sub.uid === uid && sub.channel !== "email",
  );
  if (!subscriber) {
    return (
      <NotFound
        resource={t("common:resources.subscription")}
        org={org}
        backTo="/orgs/$org/status-pages"
        backLabel={t("common:backToList", { list: t("nav:statusPages") })}
      />
    );
  }

  return (
    <div className="space-y-6 max-w-2xl">
      <div className="flex items-start justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight sm:text-2xl">
          {t("subscribers.editTitle")}
        </h1>
        <Button
          asChild
          variant="ghost"
          size="icon"
          aria-label={t("common:back")}
          data-testid="subscriber-components-back"
        >
          <Link {...back}>
            <ArrowLeft />
          </Link>
        </Button>
      </div>
      <SubscriberComponentsForm
        subscriber={subscriber}
        sections={pageQuery.data.sections}
        isPending={update.isPending}
        onCancel={() => navigate(back)}
        onSubmit={async (request) => {
          try {
            await update.mutateAsync(request);
          } catch (err) {
            toast.error(
              err instanceof ApiError
                ? err.message
                : t("subscribers.updateError"),
            );
            return;
          }
          toast.success(t("subscribers.updated"));
          navigate(back);
        }}
      />
    </div>
  );
}
