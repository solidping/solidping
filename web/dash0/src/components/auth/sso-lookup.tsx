import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Loader2, ShieldCheck } from "lucide-react";

import { apiFetch, ApiError } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { startOAuthLogin } from "@/lib/login-destination";

/**
 * "Single sign-on" on the sign-in page: the domain of the address says which
 * organization's identity provider to go to (spec 2026-12-31-01). The answer
 * never says whether the account exists.
 */
export function SsoLookup({
  org,
  email: typed,
  returnTo,
  disabled,
  defaultOpen = false,
}: {
  org: string;
  /** What the visitor has already typed in the sign-in form. */
  email?: string;
  returnTo?: string;
  disabled?: boolean;
  /** Another sign-in has just been refused in favour of this one. */
  defaultOpen?: boolean;
}) {
  const { t } = useTranslation(["auth", "common"]);
  const [open, setOpen] = useState(defaultOpen);
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  if (!open) {
    return (
      <Button
        type="button"
        variant="ghost"
        className="mt-2 w-full text-muted-foreground"
        disabled={disabled}
        onClick={() => {
          setEmail(typed ?? "");
          setOpen(true);
        }}
        data-testid="sso-lookup-open"
      >
        <ShieldCheck className="mr-2 h-4 w-4" />
        {t("ssoLookup.open")}
      </Button>
    );
  }

  const onSubmit = async () => {
    setError(undefined);
    setBusy(true);
    try {
      const { loginUrl } = await apiFetch<{ name: string; loginUrl: string }>(
        "/api/v1/auth/sso/lookup",
        { method: "POST", body: JSON.stringify({ email: email.trim() }), skipAuth: true },
      );
      startOAuthLogin({ org, providerType: "org", loginUrl, returnTo });
    } catch (err) {
      const unknown = err instanceof ApiError && err.status === 404;
      setError(
        unknown
          ? t("ssoLookup.notFound")
          : err instanceof ApiError
            ? err.message
            : t("common:unexpectedError"),
      );
      setBusy(false);
    }
  };

  return (
    <form
      className="mt-4 space-y-2 border-t pt-4"
      data-testid="sso-lookup-form"
      onSubmit={(event) => {
        event.preventDefault();
        void onSubmit();
      }}
    >
      <Label htmlFor="sso-email">{t("ssoLookup.email")}</Label>
      <div className="flex gap-2">
        <Input
          id="sso-email"
          type="email"
          autoComplete="email"
          value={email}
          onChange={(event) => setEmail(event.target.value)}
          required
          autoFocus
          aria-invalid={!!error}
          data-testid="sso-lookup-email"
        />
        <Button type="submit" disabled={busy} data-testid="sso-lookup-submit">
          {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
          {t("common:next")}
        </Button>
      </div>
      {error && (
        <p className="text-sm text-destructive" role="alert" data-testid="sso-lookup-error">
          {error}
        </p>
      )}
    </form>
  );
}
