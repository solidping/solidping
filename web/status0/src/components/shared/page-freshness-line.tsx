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
 * "Last updated: 09:41:07 · Next refresh in 0:24", under the status banner.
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
      className="sp-last-updated mt-2 flex flex-wrap items-center justify-end gap-x-3 gap-y-0.5 text-xs text-muted-foreground tabular-nums"
      data-testid="page-freshness"
      data-refresh-failed={refreshFailed ? "true" : "false"}
      translate="no"
    >
      <time
        dateTime={new Date(updatedAt).toISOString()}
        className={
          refreshFailed
            ? "inline-flex items-center gap-1.5 font-medium text-foreground"
            : undefined
        }
        data-testid="page-last-updated"
      >
        {refreshFailed ? (
          <WifiOff className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        ) : null}
        {refreshFailed
          ? t("tv.staleSince", { time })
          : t("lastUpdated", { time })}
      </time>
      {nextRefreshAt !== undefined ? (
        <span data-testid="page-next-refresh">
          {t("nextRefreshIn", { time: formatCountdown(nextRefreshAt - now) })}
        </span>
      ) : null}
    </p>
  );
}
