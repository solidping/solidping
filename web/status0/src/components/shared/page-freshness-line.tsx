import { useEffect, useState } from "react";
import { WifiOff } from "lucide-react";
import { useTranslation } from "react-i18next";
import { displayLocale } from "@/lib/display-locale";
import {
  formatCountdown,
  formatUpdatedAt,
  type PageFreshness,
} from "@/lib/page-freshness";

/** The current time, re-read every second while `ticking`. Kept in this small
 * component so the countdown never re-renders the page around it. */
function useSeconds(ticking: boolean): number {
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    if (!ticking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [ticking]);

  return now;
}

/**
 * "Last updated: 09:41:07" over "Next refresh in 0:24", to the right of the
 * title. The minimum height is the title's line height: the two lines fit in it,
 * so they take no room of their own, and a single one is centered on the title.
 *
 * When the page can no longer reach the server it says since when, instead of
 * leaving an old "All Systems Operational" on screen with nothing to tell it
 * from a live one.
 *
 * Not a live region: a screen reader must not hear a countdown. `translate="no"`
 * because the text changes every second (see NO_TRANSLATE in
 * status-page-view.tsx). `sp-last-updated` is a documented custom-CSS hook
 * (public API), do not rename.
 */
export function PageFreshnessLine({ freshness }: { freshness: PageFreshness }) {
  const { t, i18n } = useTranslation();
  const { updatedAt, refreshFailed, nextRefreshAt } = freshness;
  const now = useSeconds(nextRefreshAt !== undefined);

  if (updatedAt === 0) return null;

  // `now` is up to a second behind a refresh that just landed.
  const time = formatUpdatedAt(
    updatedAt,
    Math.max(now, updatedAt),
    displayLocale(i18n),
  );

  return (
    <p
      className="sp-last-updated flex min-h-8 max-w-[55%] shrink-0 flex-col justify-center text-right text-xs text-muted-foreground tabular-nums sm:min-h-9"
      data-testid="page-freshness"
      data-refresh-failed={refreshFailed ? "true" : "false"}
      translate="no"
    >
      <time
        dateTime={new Date(updatedAt).toISOString()}
        className={refreshFailed ? "font-medium text-foreground" : undefined}
        data-testid="page-last-updated"
      >
        {refreshFailed ? (
          <WifiOff
            className="mr-1.5 inline h-3.5 w-3.5 align-text-bottom"
            aria-hidden="true"
          />
        ) : null}
        {refreshFailed
          ? t("tv.staleSince", { time })
          : t("lastUpdated", { time })}
      </time>
      {nextRefreshAt !== undefined ? (
        // On a phone the failure text needs both lines for itself.
        <span
          className={refreshFailed ? "max-sm:hidden" : undefined}
          data-testid="page-next-refresh"
        >
          {t("nextRefreshIn", { time: formatCountdown(nextRefreshAt - now) })}
        </span>
      ) : null}
    </p>
  );
}
