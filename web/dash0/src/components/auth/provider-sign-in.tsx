import { useTranslation } from "react-i18next";
import { ShieldCheck } from "lucide-react";

import type { SSOProvider } from "@/api/client";
import { ProviderIcon } from "@/components/auth/provider-icon";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { DASH_BASE } from "@/lib/base-path";
import { startOAuthLogin } from "@/lib/login-destination";

/** Says that the organization of the person signs them in, and takes them there. */
export function ProviderSignIn({
  provider,
  org = "",
  returnTo,
  ownerHint,
}: {
  provider: SSOProvider;
  /** The organization of the page, when it has one. */
  org?: string;
  returnTo?: string;
  /** The owners keep another way in, which the sign-in page offers. */
  ownerHint?: boolean;
}) {
  const { t } = useTranslation("auth");

  return (
    <div className="mb-4 space-y-3" data-testid="provider-sign-in">
      <Alert>
        <ShieldCheck className="h-4 w-4" />
        <AlertDescription>
          <p>{t("managed.signIn", { provider: provider.name })}</p>
          {ownerHint && <p className="text-xs text-muted-foreground">{t("ssoRequired.ownerHint")}</p>}
        </AlertDescription>
      </Alert>
      <Button
        type="button"
        className="w-full"
        onClick={() =>
          startOAuthLogin({
            org,
            providerType: provider.type,
            loginUrl: provider.loginUrl,
            returnTo: returnTo ?? (org ? undefined : `${DASH_BASE}/`),
          })
        }
        data-testid="provider-sign-in-continue"
      >
        <ProviderIcon type={provider.type} className="mr-2 h-4 w-4" />
        {t("ssoRequired.continueWith", { provider: provider.name })}
      </Button>
    </div>
  );
}
