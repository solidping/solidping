import type { StatusPage } from "@/api/hooks";
import { LanguageSwitcher } from "@/components/shared/language-switcher";
import { Logo } from "@/components/ui/logo";
import { ThemeToggle } from "@/components/ui/theme-toggle";

/**
 * Brand bar of a status page: a white surface with the page's logo. The brand
 * color is confined to the logo so the page reads as one continuous document;
 * the status banner below uses status colors only.
 */
export function StatusPageHeader({
  page,
  org,
  containerWidth,
}: {
  page: StatusPage;
  org: string;
  /** Max-width class of the content below, which the bar lines up with. */
  containerWidth: string;
}) {
  return (
    <header className="sticky top-0 z-30 border-b border-border bg-background/80 backdrop-blur-md supports-[backdrop-filter]:bg-background/60">
      {/* h-12 (48px), not py-3 around a 32px logo (56px): this bar carries a
          logo, a name and two icon buttons, and the page repeats the name as
          an <h1> right below it — it does not need the height of a nav bar. */}
      <div className={`mx-auto flex h-12 ${containerWidth} items-center justify-between px-4`}>
        <div className="flex items-center gap-2.5">
          {/* `sp-logo` is added by <Logo> itself; `sp-page-name` here.
              Both are documented custom-CSS hooks (public API) — see
              web/docs/docs/features/status-pages.md. Do not rename. */}
          {page.logoUrl ? (
            /* An uploaded logo REPLACES the SolidPing mark rather than
               sitting next to it — a status page wearing two logos reads as
               a co-brand nobody asked for. `sp-logo` is kept on the <img> so
               the documented custom-CSS hook keeps working either way, and
               the alt text is the page name because that is what the mark
               stands for here. */
            <img
              src={page.logoUrl}
              alt={page.name}
              className="sp-logo h-[26px] w-auto max-w-[160px] object-contain"
              data-testid="status-page-logo"
            />
          ) : page.orgLogoUrl ? (
            /* The org's own logo is the fallback before the SolidPing mark.
               It is the org's identity, not SolidPing branding, so
               hideBranding does not hide it. */
            <img
              src={page.orgLogoUrl}
              alt={page.orgName ?? page.name}
              className="sp-logo h-[26px] w-auto max-w-[160px] object-contain"
              data-testid="status-page-org-logo"
            />
          ) : (
            <Logo size={26} />
          )}
          <span className="sp-page-name text-sm font-semibold tracking-tight">
            {page.name}
          </span>
          {page.orgName && (
            <span
              className="truncate text-xs text-muted-foreground"
              data-testid="status-page-org-name"
            >
              {page.orgName}
            </span>
          )}
        </div>
        <div className="flex items-center gap-2">
          <LanguageSwitcher org={org} slug={page.slug} />
          <ThemeToggle />
        </div>
      </div>
    </header>
  );
}
