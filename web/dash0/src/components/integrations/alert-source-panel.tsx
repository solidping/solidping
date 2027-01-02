import { useParams } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { useEscalationPolicies } from "@/api/hooks";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

const ORG_POLICY = "__org__";

/** The settings of an alert source: who its alerts page. */
export function AlertSourcePanel({
  settings,
  onChange,
}: {
  settings: Record<string, unknown>;
  onChange: (next: Record<string, unknown>) => void;
}) {
  const { t } = useTranslation("integrations");
  const { org } = useParams({ strict: false }) as { org?: string };
  const { data: policies } = useEscalationPolicies(org ?? "");
  const value =
    typeof settings.escalationPolicyUid === "string" ? settings.escalationPolicyUid : "";
  const selected = policies?.find((policy) => policy.uid === value);

  // Radix echoes "" when the stored policy has no item (not loaded yet, or
  // deleted): never a choice of the user.
  const handleChange = (next: string) => {
    if (next === "") return;
    const { ...rest } = settings;
    delete rest.escalationPolicyUid;
    onChange(next === ORG_POLICY ? rest : { ...rest, escalationPolicyUid: next });
  };

  let label = t("alertSource.policyOrg");
  if (value) label = selected?.name ?? (policies ? t("alertSource.policyDeleted") : "…");

  return (
    <div className="space-y-2" data-testid="alert-source-panel">
      <Label htmlFor="ch-alert-policy">{t("alertSource.policy")}</Label>
      <Select value={value || ORG_POLICY} onValueChange={handleChange}>
        <SelectTrigger id="ch-alert-policy" data-testid="ch-alert-policy">
          <SelectValue>{label}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ORG_POLICY} data-testid="ch-alert-policy-org">
            {t("alertSource.policyOrg")}
          </SelectItem>
          {(policies ?? []).map((policy) => (
            <SelectItem
              key={policy.uid}
              value={policy.uid}
              data-testid={`ch-alert-policy-${policy.uid}`}
            >
              {policy.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p className="text-xs text-muted-foreground">{t("alertSource.policyHelp")}</p>
    </div>
  );
}
