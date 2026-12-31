import { useTranslation } from "react-i18next";
import { ShieldCheck } from "lucide-react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { safeReturnTo } from "@/api/client";
import { useAuth } from "@/contexts/AuthContext";
import { useSignInAgain } from "@/lib/sign-in-again";

/**
 * Says why part of the account is out of reach, and offers the way to it: the
 * identity provider of one organization opened this session, for a member from
 * outside its domains (spec 2026-12-31-01). Renders nothing for another session.
 */
export function LimitedSessionNotice({ secondFactor }: { secondFactor?: boolean }) {
  const { t } = useTranslation("auth");
  const { user } = useAuth();
  const signInAgain = useSignInAgain();

  if (!user?.limitedTo) return null;

  const { slug, organization, provider } = user.limitedTo;

  return (
    <Alert data-testid="limited-session">
      <ShieldCheck className="h-4 w-4" />
      <AlertDescription className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <span>
          {secondFactor
            ? t("limited.secondFactor", { organization })
            : t("limited.notice", { organization, provider })}
        </span>
        <Button
          variant="outline"
          size="sm"
          className="shrink-0"
          data-testid="limited-session-other-way"
          onClick={() => void signInAgain(slug, safeReturnTo(window.location.pathname))}
        >
          {t("ssoRequired.otherWay")}
        </Button>
      </AlertDescription>
    </Alert>
  );
}
