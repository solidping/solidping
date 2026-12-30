import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

/**
 * On a check page, next to why the chosen agent does not run it: to the check's
 * form, which offers the other agents and the relay (spec 2026-12-30-02).
 */
export function ChangeRunsOnButton({ org, checkUid, testId }: { org: string; checkUid: string; testId: string }) {
  const { t } = useTranslation("checks");

  return (
    <Button asChild size="sm" variant="outline" className="h-auto min-h-9 whitespace-normal" data-testid={testId}>
      <Link to="/orgs/$org/checks/$checkUid/edit" params={{ org, checkUid }} data-testid={testId}>
        {t("agentChoice.changeRunsOn")}
      </Link>
    </Button>
  );
}
