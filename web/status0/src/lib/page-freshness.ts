/**
 * How fresh the data on screen is: when the page last got an answer from the
 * server, whether the latest try failed, and when the next one is due.
 */
export interface PageFreshness {
  /** Epoch ms of the last successful read; 0 before the first one. */
  updatedAt: number;
  /** The latest refresh got no answer, so the page shows older data. */
  refreshFailed: boolean;
  /** Epoch ms of the next automatic refresh; undefined when none is planned. */
  nextRefreshAt?: number;
}

export function pageFreshness({
  updatedAt,
  failedAt,
  paused,
  interval,
}: {
  updatedAt: number;
  /** Epoch ms of the last failed read, 0 when none failed. */
  failedAt: number;
  /** The browser is offline: the read waits for the network, not for a timer. */
  paused: boolean;
  /** Refetch interval in ms; false when automatic refresh is off. */
  interval: number | false;
}): PageFreshness {
  return {
    updatedAt,
    refreshFailed: updatedAt > 0 && (paused || failedAt > updatedAt),
    // React Query restarts its timer after every answer, good or bad.
    nextRefreshAt:
      interval === false || paused || updatedAt === 0
        ? undefined
        : Math.max(updatedAt, failedAt) + interval,
  };
}

/** Time left as "0:24" or "4:59": reads the same in every language. */
export function formatCountdown(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

/** Wall-clock time of the last read, with the date once it is not today: a tab
 * can stay open for days with automatic refresh off. */
export function formatUpdatedAt(
  updatedAt: number,
  now: number,
  locale: string,
): string {
  const date = new Date(updatedAt);
  const sameDay = date.toDateString() === new Date(now).toDateString();
  return new Intl.DateTimeFormat(locale, {
    dateStyle: sameDay ? undefined : "medium",
    timeStyle: "medium",
  }).format(date);
}
