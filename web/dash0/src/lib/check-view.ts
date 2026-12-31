import { useMemo } from "react";
import {
  useLocation,
  useSearch,
  type HistoryState,
  type RegisteredRouter,
} from "@tanstack/react-router";

// The check page keeps its whole view (chart period, zoom, region, filters) in
// its URL. A result opened from it carries that view in the history entry's
// state, so the links back to the check restore it. Not in the result's URL: a
// shared result link should not carry how its sender was reading the chart.

const CHECK_ROUTE = "/orgs/$org/checks/$checkUid/";

type CheckView =
  RegisteredRouter["routesById"][typeof CHECK_ROUTE]["types"]["fullSearchSchema"];

declare module "@tanstack/history" {
  interface HistoryState {
    checkView?: CheckView;
  }
}

const DEFAULT_VIEW: CheckView = {
  graphPeriod: undefined,
  graphFull: undefined,
  region: undefined,
};

/** The `state` to open a result with: the current view of the check page. */
export function useOpenResultState(): HistoryState {
  const view = useSearch({ from: CHECK_ROUTE, shouldThrow: false });
  return useMemo(
    () =>
      view
        ? // One-shot params of the creation flow: going back must not reopen
          // the publish dialog.
          { checkView: { ...view, publish: undefined, created: undefined } }
        : {},
    [view],
  );
}

/**
 * The `search` of a link from a result back to its check: the view the result
 * was opened from, or the default view (direct link, new tab, other page).
 */
export function useBackToCheckSearch(): CheckView {
  return useLocation({ select: (l) => l.state.checkView }) ?? DEFAULT_VIEW;
}
