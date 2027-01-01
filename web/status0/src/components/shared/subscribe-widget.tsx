import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Rss } from "lucide-react";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { useSubscribe, type StatusPageSection } from "@/api/hooks";
import { ApiError } from "@/api/client";
import { ComponentChoice } from "@/components/shared/component-choice";
import {
  WHOLE_PAGE,
  choiceToSend,
  followableSections,
} from "@/lib/component-choice";
import { PRIMARY_BUTTON_CLASSES } from "@/lib/primary-button";

interface SubscribeWidgetProps {
  org: string;
  statusPageUid: string;
  sections?: StatusPageSection[];
  feedUrl: string;
}

// SubscribeWidget lets a visitor subscribe to status updates by email
// (double opt-in: they receive a confirmation mail) and links to the Atom feed.
export function SubscribeWidget({
  org,
  statusPageUid,
  sections,
  feedUrl,
}: SubscribeWidgetProps) {
  const { t } = useTranslation();
  const [email, setEmail] = useState("");
  const [choice, setChoice] = useState(WHOLE_PAGE);
  const subscribe = useSubscribe();

  const followable = followableSections(sections);
  // With one component, the component and the page are the same thing.
  const canChoose =
    followable.reduce((n, section) => n + section.components.length, 0) > 1;
  const componentUids = canChoose ? choiceToSend(choice, followable) : null;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!email.trim() || componentUids === undefined) return;
    subscribe.mutate({
      org,
      statusPageUid,
      email: email.trim(),
      componentUids,
    });
  };

  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle className="text-lg">{t("subscribe.title")}</CardTitle>
      </CardHeader>
      <CardContent>
        {subscribe.isSuccess ? (
          <div
            role="status"
            // Same soft-tint recipe as the success badge variant
            // (components/ui/badge.tsx) — a --status-ok-themed surface
            // instead of hardcoded green-*/dark:green-* literals, so it
            // tracks the palette automatically instead of needing its own
            // dark-mode pair.
            className="rounded-md border border-status-ok/25 bg-status-ok/15 px-4 py-3 text-sm text-status-ok-foreground"
          >
            {t("subscribe.checkInbox")}
          </div>
        ) : (
          <form
            onSubmit={onSubmit}
            className={`flex flex-col gap-3 ${
              canChoose ? "sm:items-start" : "sm:flex-row sm:items-start"
            }`}
          >
            <div className={canChoose ? "w-full" : "flex-1"}>
              <label htmlFor="subscribe-email" className="sr-only">
                {t("subscribe.emailLabel")}
              </label>
              <input
                id="subscribe-email"
                type="email"
                required
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder={t("subscribe.emailPlaceholder")}
                className="w-full rounded-md border border-input bg-background px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-ring"
                disabled={subscribe.isPending}
                data-testid="subscribe-email"
                aria-invalid={subscribe.isError}
                aria-describedby={
                  subscribe.isError ? "subscribe-error" : undefined
                }
              />
              {subscribe.isError && (
                // --destructive (not a hardcoded red-*) so this stays legible
                // and on-brand in dark mode like every other destructive
                // surface in the app. role="alert" announces the failure
                // without moving focus; aria-describedby on the input links
                // it to what went wrong.
                <p
                  id="subscribe-error"
                  role="alert"
                  className="mt-1 text-sm text-destructive"
                >
                  {/* A 4xx from the server almost always means the address
                      itself was rejected (format, disposable domain, blocked
                      recipient): name the likely cause instead of a generic
                      "something went wrong". Server trouble and network
                      failures keep the generic message. */}
                  {subscribe.error instanceof ApiError &&
                  subscribe.error.status !== undefined &&
                  subscribe.error.status >= 400 &&
                  subscribe.error.status < 500
                    ? t("subscribe.errorInvalid")
                    : t("subscribe.error")}
                </p>
              )}
            </div>
            {canChoose && (
              <div className="w-full">
                <ComponentChoice
                  sections={followable}
                  value={choice}
                  onChange={setChoice}
                  disabled={subscribe.isPending}
                  incomplete={componentUids === undefined}
                />
              </div>
            )}
            {/* The electric-identity gradient button (see PRIMARY_BUTTON_CLASSES).
                translate="no" — the label swaps between two strings while the
                button element itself is reused, so React rewrites this text
                node. A translator that has re-parented it into a <font> turns
                that into "removeChild on Node". See NO_TRANSLATE in
                status-page-view.tsx. */}
            <button
              type="submit"
              disabled={subscribe.isPending || componentUids === undefined}
              className={`${PRIMARY_BUTTON_CLASSES} px-4`}
              data-testid="subscribe-submit"
              translate="no"
            >
              {subscribe.isPending
                ? t("subscribe.submitting")
                : t("subscribe.submit")}
            </button>
          </form>
        )}

        {/* Say out loud that self-serve is email-only, so a visitor looking
            for a webhook or Slack option knows it exists and who to ask —
            rather than concluding the product does not have it. Registering a
            delivery URL is operator-side by design: there is no way to verify
            that a visitor owns the webhook they paste. */}
        <p className="mt-3 text-xs text-muted-foreground">
          {t("subscribe.emailOnlyNote")}
        </p>

        <div className="mt-3">
          <a
            href={feedUrl}
            target="_blank"
            rel="noreferrer noopener"
            className="inline-flex min-h-6 items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground"
          >
            <Rss className="h-4 w-4" aria-hidden="true" />
            {t("subscribe.feedLink")}
            <span className="sr-only">{t("opensInNewTab")}</span>
          </a>
        </div>
      </CardContent>
    </Card>
  );
}
