import { useEffect, useState, type ReactNode } from "react";
import { useParams } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import {
  isLinkExpiredError,
  isLockedError,
  isNotFoundError,
  unsubscribeUrl,
  useManagedSubscription,
  usePublicStatusPage,
  useSendFreshLink,
  useUpdateManagedSubscription,
  type ManagedSubscription,
  type StatusPage,
} from "@/api/hooks";
import { ComponentChoice } from "@/components/shared/component-choice";
import { StatusPageHeader } from "@/components/shared/status-page-header";
import { UnlockForm } from "@/components/shared/unlock-form";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { useLanguageFromPage } from "@/hooks/useLanguageFromPage";
import { choiceToSend, followableSections } from "@/lib/component-choice";
import { PRIMARY_BUTTON_CLASSES } from "@/lib/primary-button";
import { readSpPage } from "@/lib/sp-page";
import { themeToCss } from "@/lib/theme-css";
import { StatusPageError } from "./status-page-error";

/**
 * The page of one email subscription (spec 2027-01-01-07): what it follows, how
 * to change it, and how to end it. Opening it changes nothing.
 *
 * It reads two things: the subscription, which the signed token of the link
 * gives access to, and the status page, which names the components. They fail
 * apart: an expired link gets the offer of a fresh one even on a locked page,
 * and a locked page still shows how to unsubscribe.
 */
function SubscriptionPage({ org, slug }: { org: string; slug: string }) {
  const { t } = useTranslation();
  const [token] = useState(
    () => new URLSearchParams(window.location.search).get("token") ?? "",
  );
  const subscription = useManagedSubscription(token);
  // Names only: no availability, no response time, no updates.
  const pageQuery = usePublicStatusPage(org, slug, { include: [] });
  const page = pageQuery.data;

  useLanguageFromPage(org, slug, page);

  if (token === "" || isNotFoundError(subscription.error)) {
    return (
      <Frame page={page} org={org}>
        <Message
          title={t("manage.invalidTitle")}
          body={t("manage.invalidBody")}
          testId="subscription-invalid"
        />
      </Frame>
    );
  }

  if (isLinkExpiredError(subscription.error)) {
    return (
      <Frame page={page} org={org}>
        <ExpiredLink token={token} />
      </Frame>
    );
  }

  if (subscription.isLoading || pageQuery.isLoading) {
    return (
      <div className="min-h-screen flex items-center justify-center">
        <div className="text-muted-foreground">{t("loading")}</div>
      </div>
    );
  }

  if (isLockedError(pageQuery.error)) {
    return (
      <UnlockForm
        org={org}
        slug={slug}
        onUnlocked={() => pageQuery.refetch()}
        footer={
          <p className="mt-6 text-center text-sm">
            <UnsubscribeLink token={token} />
          </p>
        }
      />
    );
  }

  if (!subscription.data || !page) {
    return (
      <StatusPageError
        error={subscription.error ?? pageQuery.error}
        onRetry={() => {
          if (!subscription.data) subscription.refetch();
          if (!page) pageQuery.refetch();
        }}
      />
    );
  }

  return (
    <Frame page={page} org={org}>
      {subscription.data.statusPageUid === page.uid ? (
        <Subscription
          page={page}
          token={token}
          subscription={subscription.data}
        />
      ) : (
        <Message
          title={t("manage.invalidTitle")}
          body={t("manage.invalidBody")}
          testId="subscription-invalid"
        />
      )}
    </Frame>
  );
}

/** The look of the status page around a card, once the page is known. */
function Frame({
  page,
  org,
  children,
}: {
  page: StatusPage | undefined;
  org: string;
  children: ReactNode;
}) {
  const themeCss = themeToCss(page?.settings?.theme);

  return (
    <main className="min-h-screen">
      {themeCss ? <style>{themeCss}</style> : null}
      {page?.customCss ? <style>{page.customCss}</style> : null}
      {page && (
        <StatusPageHeader page={page} org={org} containerWidth="max-w-xl" />
      )}
      <div className="mx-auto max-w-xl px-4 py-12">
        <Card>{children}</Card>
      </div>
    </main>
  );
}

function Title({ children }: { children: ReactNode }) {
  return (
    <CardHeader className="pb-2">
      <CardTitle className="text-lg">
        <h1>{children}</h1>
      </CardTitle>
    </CardHeader>
  );
}

function Message({
  title,
  body,
  testId,
}: {
  title: string;
  body: string;
  testId: string;
}) {
  return (
    <div data-testid={testId}>
      <Title>{title}</Title>
      <CardContent>
        <p className="text-sm text-muted-foreground">{body}</p>
      </CardContent>
    </div>
  );
}

function UnsubscribeLink({ token }: { token: string }) {
  const { t } = useTranslation();

  return (
    <a
      href={unsubscribeUrl(token)}
      className="inline-flex min-h-6 items-center text-sm text-muted-foreground underline hover:text-foreground"
      data-testid="subscription-unsubscribe"
    >
      {t("manage.unsubscribe")}
    </a>
  );
}

function ExpiredLink({ token }: { token: string }) {
  const { t } = useTranslation();
  const send = useSendFreshLink(token);

  if (send.isSuccess) {
    return (
      <Message
        title={t("manage.freshSentTitle")}
        body={t("manage.freshSentBody")}
        testId="subscription-fresh-link-sent"
      />
    );
  }

  return (
    <div data-testid="subscription-expired">
      <Title>{t("manage.expiredTitle")}</Title>
      <CardContent className="space-y-4">
        <p className="text-sm text-muted-foreground">
          {t("manage.expiredBody")}
        </p>
        {send.isError && (
          <p role="alert" className="text-sm text-destructive">
            {t("subscribe.error")}
          </p>
        )}
        <button
          type="button"
          onClick={() => send.mutate()}
          disabled={send.isPending}
          className={`${PRIMARY_BUTTON_CLASSES} px-4`}
          data-testid="subscription-send-fresh-link"
        >
          {t("manage.sendFreshLink")}
        </button>
      </CardContent>
    </div>
  );
}

function Subscription({
  page,
  token,
  subscription,
}: {
  page: StatusPage;
  token: string;
  subscription: ManagedSubscription;
}) {
  const { t } = useTranslation();
  const [choice, setChoice] = useState({
    wholePage: subscription.componentUids === null,
    uids: subscription.componentUids ?? [],
  });
  const save = useUpdateManagedSubscription(token);

  const title = t("manage.title");
  useEffect(() => {
    document.title = `${title} - ${page.name}`;
  }, [title, page.name]);

  const sections = followableSections(page.sections);
  const componentUids = choiceToSend(choice, sections);

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        if (componentUids !== undefined) save.mutate(componentUids);
      }}
      data-testid="subscription-form"
    >
      <Title>{title}</Title>
      <CardContent className="space-y-4">
        <p className="text-sm text-muted-foreground">
          {t("manage.intro")}{" "}
          <span
            className="font-medium text-foreground"
            data-testid="subscription-email"
          >
            {subscription.email}
          </span>
        </p>

        {subscription.componentUids?.length === 0 && (
          <p
            className="rounded-md border border-border bg-muted px-3 py-2 text-sm"
            data-testid="subscription-follows-nothing"
          >
            {t("manage.followsNothing")}
          </p>
        )}

        <ComponentChoice
          sections={sections}
          value={choice}
          onChange={(next) => {
            save.reset();
            setChoice(next);
          }}
          disabled={save.isPending}
          incomplete={componentUids === undefined}
        />

        {save.isError && (
          <p
            role="alert"
            className="text-sm text-destructive"
            data-testid="subscription-save-error"
          >
            {t("subscribe.error")}
          </p>
        )}

        <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
          <button
            type="submit"
            disabled={save.isPending || componentUids === undefined}
            className={`${PRIMARY_BUTTON_CLASSES} px-4`}
            data-testid="subscription-save"
          >
            {t("manage.save")}
          </button>
          <p
            role="status"
            className="text-sm text-status-ok-foreground"
            data-testid="subscription-saved"
          >
            {save.isSuccess ? t("manage.saved") : ""}
          </p>
          <span className="ml-auto">
            <UnsubscribeLink token={token} />
          </span>
        </div>
      </CardContent>
    </form>
  );
}

/** `/{org}/{slug}/subscription`. */
export function SlugSubscriptionRoute() {
  const { org, slug } = useParams({ from: "/$org/$slug_/subscription" });

  return <SubscriptionPage org={org} slug={slug} />;
}

/** `/subscription` on a custom domain, whose host names the page. */
export function CustomDomainSubscriptionRoute() {
  const spPage = readSpPage();

  if (!spPage) return <StatusPageError error={undefined} onRetry={() => {}} />;

  return <SubscriptionPage org={spPage.org} slug={spPage.slug} />;
}
