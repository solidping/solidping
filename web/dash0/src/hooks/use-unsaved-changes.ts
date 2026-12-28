import { useBlocker } from "@tanstack/react-router";
import { snapshotsEqual } from "@/lib/form-snapshot";

/**
 * Narrow, structural view of the blocker resolver `useBlocker` returns with
 * `withResolver: true` (the full `BlockerResolver` type is not exported by
 * @tanstack/react-router, so the forms only rely on this surface).
 */
export interface UnsavedChangesBlocker {
  status: "blocked" | "idle";
  proceed: (() => void) | undefined;
  reset: (() => void) | undefined;
}

/** The part of the router's blocker locations the guard compares. */
interface GuardedLocation {
  pathname: string;
  search: unknown;
}

function searchParam(location: GuardedLocation, name: string): unknown {
  return (location.search as Record<string, unknown> | undefined)?.[name];
}

/**
 * Whether a navigation takes the user away from the form. A new pathname does,
 * and it covers the same route with other params (another org, another entity).
 * A search-only change does not, since the forms read their search params on
 * mount only, unless it touches one of `leavingSearchParams`.
 */
function leavesForm(
  current: GuardedLocation,
  next: GuardedLocation,
  leavingSearchParams: readonly string[],
): boolean {
  return (
    current.pathname !== next.pathname ||
    leavingSearchParams.some(
      (name) =>
        !snapshotsEqual(searchParam(current, name), searchParam(next, name)),
    )
  );
}

/**
 * Blocks SPA navigation (and, via TanStack Router's own `enableBeforeUnload`
 * default, tab close / reload) while the caller reports unsaved changes.
 *
 * A navigation that stays on the page and only rewrites the search (the
 * new-check form mirrors its type in `?checkType=`) goes through without a
 * prompt. A page that swaps its form out on a search param must name that
 * param in `leavingSearchParams`, or the edits are lost silently.
 *
 * Uses `useBlocker({ shouldBlockFn, withResolver: true })` — the resolver
 * variant of the installed @tanstack/react-router API — so the caller gets a
 * `blocker` it can inspect (`blocker.status === "blocked"`) and resolve
 * (`blocker.proceed()` to leave, `blocker.reset()` to stay). Render the
 * companion `LeaveConfirmDialog` to turn that state into a UI.
 *
 * Notes:
 *  - The hook must run inside the router context (it reads the router's
 *    history); tests mock `useBlocker` accordingly.
 *  - When `dirty` is false the blocker is `disabled`, so nothing is
 *    registered with the history and no `beforeunload` handler exists — a
 *    pristine form never prompts.
 *  - The router re-registers the blocker whenever `shouldBlockFn`'s identity
 *    changes (every render), so the closure always consults the latest
 *    render's dirty value. Forms that navigate right after a successful save
 *    should additionally silence the guard with a saved flag rendered into
 *    `dirty` (see the forms' `savedBypass` state) — the pending-state render
 *    that precedes the post-save navigation carries it.
 */
export function useUnsavedChanges(
  dirty: boolean,
  leavingSearchParams: readonly string[] = [],
): {
  blocker: UnsavedChangesBlocker;
} {
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) =>
      dirty && leavesForm(current, next, leavingSearchParams),
    withResolver: true,
    disabled: !dirty,
  });

  return { blocker };
}
