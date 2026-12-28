import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, CircleAlert, Loader2, Pencil, X } from "lucide-react";
import { cn } from "@/lib/utils";
import type { FormChange } from "@/lib/form-changes";
import { NO_CAPTURE_CLASS } from "@/lib/no-capture";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";

export interface FormSectionLink {
  /** DOM id of the group of sections the link scrolls to. */
  id: string;
  label: string;
  /** A dot: something in the group differs from the defaults. */
  customized?: boolean;
  /** A red mark: a field of the group must be fixed. Wins over the dot. */
  error?: boolean;
}

export interface FormSectionBarProps {
  sections: FormSectionLink[];
  /** The unsaved changes, or null on a form that creates something. */
  changes: FormChange[] | null;
  /** How many fields must be fixed. Replaces the changes while above 0. */
  problemCount: number;
  onShowProblems: () => void;
  onCancel: () => void;
  isPending: boolean;
  submitLabel: string;
  pendingLabel: string;
  /** Prefix of the data-testid of Cancel and Save ("check"). */
  testIdPrefix: string;
}

const scrollBehavior = (): ScrollBehavior =>
  window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth";

/** Without a scroll event for this long, the page is at rest. */
const SCROLL_REST_MS = 300;

/**
 * Which group is being read: the last one whose top went past the bar, and the
 * last one of all at the end of the page, where a short group cannot reach the
 * top. A group picked in the bar stays current until the page has come to rest
 * and scrolls again, for the same reason.
 */
function useCurrentSection(ids: string[], barRef: React.RefObject<HTMLDivElement | null>) {
  const [current, setCurrent] = useState(ids[0]);
  const picked = useRef<string | null>(null);
  const lastMove = useRef(0);
  const key = ids.join(" ");

  useEffect(() => {
    const list = key.split(" ");
    let frame = 0;
    const update = () => {
      frame = 0;
      if (picked.current) return;
      const limit = (barRef.current?.getBoundingClientRect().bottom ?? 0) + 32;
      const atEnd =
        window.scrollY > 0 &&
        window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 2;
      const passed = list.filter((id) => {
        const top = document.getElementById(id)?.getBoundingClientRect().top;
        return top !== undefined && top <= limit;
      });
      setCurrent((atEnd ? list[list.length - 1] : passed[passed.length - 1]) ?? list[0]);
    };
    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(update);
    };
    const onScroll = () => {
      const now = performance.now();
      if (now - lastMove.current > SCROLL_REST_MS) picked.current = null;
      lastMove.current = now;
      schedule();
    };

    update();
    window.addEventListener("scroll", onScroll, { passive: true });
    window.addEventListener("resize", schedule);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("scroll", onScroll);
      window.removeEventListener("resize", schedule);
    };
  }, [key, barRef]);

  const pick = useCallback((id: string) => {
    picked.current = id;
    lastMove.current = performance.now();
    setCurrent(id);
    document.getElementById(id)?.scrollIntoView({ behavior: scrollBehavior(), block: "start" });
  }, []);

  /** The page is about to go somewhere else: follow it again. */
  const release = useCallback(() => {
    picked.current = null;
  }, []);

  return { current, pick, release };
}

function showLink(nav: HTMLElement | null, id: string | undefined) {
  const link = nav?.querySelector<HTMLElement>(`[data-section="${id}"]`);
  if (!nav || !link || nav.scrollWidth <= nav.clientWidth) return;
  nav.scrollTo({
    left: link.offsetLeft - (nav.clientWidth - link.offsetWidth) / 2,
    behavior: scrollBehavior(),
  });
}

/** A red mark for a field to fix, else a dot for values that are not the defaults. */
function SectionMark({ section, testIdPrefix }: { section: FormSectionLink; testIdPrefix: string }) {
  const { t } = useTranslation("common");
  if (section.error) {
    return (
      <span
        className="flex size-4 shrink-0 items-center justify-center rounded-full bg-destructive text-[11px] font-bold leading-none text-white"
        data-testid={`${testIdPrefix}-error-${section.id}`}
      >
        <span aria-hidden="true">!</span>
        <span className="sr-only">{t("formBar.hasErrors")}</span>
      </span>
    );
  }
  if (!section.customized) return null;
  return (
    <span
      className="size-1.5 shrink-0 rounded-full bg-primary"
      data-testid={`${testIdPrefix}-customized-${section.id}`}
    >
      <span className="sr-only">{t("customized")}</span>
    </span>
  );
}

/** The links on a phone, where they do not fit side by side: a menu named
 * after the group being read. */
function SectionMenu({
  sections,
  current,
  onPick,
}: {
  sections: FormSectionLink[];
  current: string;
  onPick: (id: string) => void;
}) {
  const { t } = useTranslation("common");
  const section = sections.find((s) => s.id === current) ?? sections[0];

  return (
    <nav aria-label={t("formBar.sections")} className="-ml-3 mr-auto min-w-0 sm:hidden">
      {/* Not modal: a modal menu blocks the scroll its items start. */}
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            className={cn("h-11 max-w-full gap-1.5 px-3", section.error && "text-destructive hover:text-destructive")}
            data-testid="form-section-menu"
          >
            <span className="truncate">{section.label}</span>
            <SectionMark section={section} testIdPrefix="form-section-menu-current" />
            <ChevronDown className="text-muted-foreground" aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" collisionPadding={16} className="min-w-56">
          {sections.map((s) => (
            <DropdownMenuItem
              key={s.id}
              onSelect={() => onPick(s.id)}
              aria-current={s.id === current ? "true" : undefined}
              className={cn(
                "min-h-11",
                s.id === current && "font-semibold",
                s.error && "text-destructive focus:text-destructive",
              )}
              data-testid={`form-section-menu-${s.id}`}
            >
              {s.label}
              <SectionMark section={s} testIdPrefix="form-section-menu" />
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </nav>
  );
}

/** "2 changes", or an icon and the number on a phone. */
function CompactCount({ icon: Icon, count, label }: { icon: typeof Pencil; count: number; label: string }) {
  return (
    <>
      <span className="flex items-center gap-1 sm:hidden" aria-hidden="true">
        <Icon />
        {count}
      </span>
      <span className="max-sm:sr-only">{label}</span>
    </>
  );
}

/**
 * The bar of a long form: links to its groups of sections, what is not saved
 * yet, Cancel and Save, always in reach. One row when it fits, else the
 * buttons above the links. On a phone the links are a menu, on the same row.
 *
 * It must be a direct child of the `<form>`. It publishes its height there as
 * `--form-bar-height`: give the scroll targets of the form a matching
 * `scroll-margin-top` (`scroll-mt-(--form-bar-height)`), or they land under it.
 */
export function FormSectionBar({
  sections,
  changes,
  problemCount,
  onShowProblems,
  onCancel,
  isPending,
  submitLabel,
  pendingLabel,
  testIdPrefix,
}: FormSectionBarProps) {
  const { t } = useTranslation("common");
  const barRef = useRef<HTMLDivElement>(null);
  const navRef = useRef<HTMLElement>(null);
  const { current, pick, release } = useCurrentSection(sections.map((s) => s.id), barRef);

  useLayoutEffect(() => {
    const bar = barRef.current;
    const form = bar?.parentElement;
    if (!bar || !form) return;
    const publish = () => form.style.setProperty("--form-bar-height", `${bar.offsetHeight + 12}px`);
    publish();
    const observer = new ResizeObserver(publish);
    observer.observe(bar);
    return () => observer.disconnect();
  }, []);

  // On a narrow screen the links scroll sideways: bring the current group in
  // sight, and a group that gets an error when it gets it.
  const firstError = sections.find((s) => s.error)?.id;
  useEffect(() => showLink(navRef.current, current), [current]);
  useEffect(() => showLink(navRef.current, firstError), [firstError]);

  return (
    <div
      ref={barRef}
      data-testid="form-section-bar"
      className="sticky top-0 z-20 -mx-4 flex items-center gap-x-2 border-b bg-background/95 px-4 backdrop-blur supports-[backdrop-filter]:bg-background/85 sm:-mx-3 sm:flex-wrap-reverse sm:gap-x-3 sm:px-3"
    >
      <SectionMenu sections={sections} current={current} onPick={pick} />
      <nav
        ref={navRef}
        aria-label={t("formBar.sections")}
        className="relative hidden min-w-0 max-w-full grow-[999] sm:flex gap-1 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
      >
        {sections.map((section) => (
          <button
            key={section.id}
            type="button"
            data-section={section.id}
            data-testid={`form-section-link-${section.id}`}
            aria-current={section.id === current ? "true" : undefined}
            onClick={() => pick(section.id)}
            className={cn(
              "flex h-11 shrink-0 items-center gap-1.5 whitespace-nowrap border-b-2 border-transparent px-2 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
              section.id === current && "border-primary text-foreground",
              section.error && "text-destructive hover:text-destructive",
            )}
          >
            {section.label}
            <SectionMark section={section} testIdPrefix="form-section" />
          </button>
        ))}
      </nav>
      <div className="flex shrink-0 items-center justify-end gap-2 py-1.5 sm:min-w-0 sm:shrink sm:grow sm:flex-wrap">
        <div className="shrink-0 text-sm sm:mr-1" role="status">
          {problemCount > 0 ? (
            <Button
              type="button"
              variant="link"
              className="h-9 px-0 text-destructive max-sm:h-11 max-sm:px-2"
              onClick={() => {
                release();
                onShowProblems();
              }}
              data-testid="form-problems-button"
            >
              <CompactCount icon={CircleAlert} count={problemCount} label={t("formBar.toFix", { count: problemCount })} />
            </Button>
          ) : changes === null ? null : changes.length === 0 ? (
            <span className="whitespace-nowrap text-muted-foreground max-sm:sr-only" data-testid="form-no-changes">
              {t("formBar.noChanges")}
            </span>
          ) : (
            <ChangeList changes={changes} />
          )}
        </div>
        <Button
          type="button"
          variant="outline"
          className="max-sm:size-11 max-sm:p-0"
          onClick={onCancel}
          data-testid={`${testIdPrefix}-cancel-button`}
        >
          <X className="sm:hidden" aria-hidden="true" />
          <span className="max-sm:sr-only">{t("cancel")}</span>
        </Button>
        <Button
          type="submit"
          className="max-sm:h-11 max-sm:px-3"
          disabled={isPending}
          data-testid={`${testIdPrefix}-submit-button`}
          data-submit-shortcut
        >
          {isPending ? (
            <>
              <Loader2 className="mr-2 h-4 w-4 animate-spin" />
              {pendingLabel}
            </>
          ) : (
            submitLabel
          )}
        </Button>
      </div>
    </div>
  );
}

/**
 * "2 changes", and what they are: field, old value, new value.
 *
 * The values are typed ones shown as page text, which the session replay would
 * record: `maskAllInputs` only covers form fields. Every value is therefore
 * blocked with `ph-no-capture`, whatever its key, so a new field cannot be
 * missed. The label of the field stays readable in the replay.
 */
function ChangeList({ changes }: { changes: FormChange[] }) {
  const { t } = useTranslation("common");
  const titleId = useId();
  const value = (text: string | null) => text || t("formBar.notSet");

  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="link"
          className="h-9 px-0 max-sm:h-11 max-sm:px-2"
          data-testid="form-changes-button"
        >
          <CompactCount icon={Pencil} count={changes.length} label={t("formBar.changes", { count: changes.length })} />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        collisionPadding={16}
        aria-labelledby={titleId}
        className="max-h-[min(24rem,var(--radix-popover-content-available-height))] w-[min(24rem,calc(100vw-2rem))] overflow-y-auto"
        data-testid="form-changes-list"
      >
        <h2 id={titleId} className="px-4 pt-3 text-sm font-semibold">
          {t("unsavedChangesTitle")}
        </h2>
        <ul className="divide-y px-4 pb-1 text-sm">
          {changes.map((change) => (
            <li key={change.key} className="py-2 [overflow-wrap:anywhere]" data-testid={`form-change-${change.key}`}>
              <div className="font-medium">{change.label}</div>
              {change.before === null && change.after === null ? (
                <div className="text-muted-foreground">{t("formBar.edited")}</div>
              ) : (
                <>
                  <div className={cn("line-clamp-3 text-muted-foreground", NO_CAPTURE_CLASS)}>{value(change.before)}</div>
                  <div className={cn("line-clamp-3", NO_CAPTURE_CLASS)}>
                    <span className="text-muted-foreground">→ </span>
                    {value(change.after)}
                  </div>
                </>
              )}
            </li>
          ))}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
