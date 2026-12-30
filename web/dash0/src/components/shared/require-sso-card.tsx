import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertCircle, AlertTriangle, Check } from "lucide-react";

import { ApiError } from "@/api/client";
import { useUpdateOrgSettings, type AuthProvider, type OrgSettings } from "@/api/hooks";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";

/**
 * "Single sign-on" (spec 2026-12-30-02): one switch per identity provider the
 * org can require. Hidden when the server has none configured. A provider still
 * required but no longer configured stays listed, so that it can be turned off.
 */
export function RequireSsoCard({ org, settings }: { org: string; settings?: OrgSettings }) {
  const { t } = useTranslation("org");
  const update = useUpdateOrgSettings(org);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  const required = settings?.requiredSsoProviders ?? [];
  const available = settings?.availableSsoProviders ?? [];
  const gone: AuthProvider[] = required
    .filter((type) => !available.some((provider) => provider.type === type))
    .map((type) => ({ type, name: type.toUpperCase() }));
  const providers = [...available, ...gone];

  if (providers.length === 0) return null;

  const onChange = async (type: string, next: boolean) => {
    setError(null);
    setSaved(false);

    try {
      await update.mutateAsync({
        requiredSsoProviders: next ? [...required, type] : required.filter((p) => p !== type),
      });
      setSaved(true);
      setTimeout(() => setSaved(false), 3000);
    } catch (err) {
      if (err instanceof ApiError && err.code === "SSO_REQUIRED_FOR_ACTOR") {
        setError(t("settings.requireSso.actorNotSso"));
      } else {
        setError(err instanceof ApiError ? err.message : t("settings.unexpectedError"));
      }
    }
  };

  return (
    <Card className="mt-6" data-testid="require-sso-card">
      <CardHeader>
        <CardTitle>{t("settings.requireSso.title")}</CardTitle>
        <CardDescription>{t("settings.requireSso.description")}</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {error && (
          <Alert variant="destructive" data-testid="require-sso-error">
            <AlertCircle className="h-4 w-4" />
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}

        {saved && (
          <Alert data-testid="require-sso-saved">
            <Check className="h-4 w-4" />
            <AlertDescription>{t("settings.saved")}</AlertDescription>
          </Alert>
        )}

        {providers.map((provider) => (
          <div key={provider.type} className="flex items-center justify-between gap-4">
            <Label htmlFor={`require-sso-${provider.type}`}>
              {t("settings.requireSso.label", { provider: provider.name })}
            </Label>
            <Switch
              id={`require-sso-${provider.type}`}
              checked={required.includes(provider.type)}
              onCheckedChange={(next) => void onChange(provider.type, next)}
              disabled={update.isPending}
              data-testid={`require-sso-switch-${provider.type}`}
            />
          </div>
        ))}

        {settings?.ownersWithSsoFallback === 0 ? (
          <p
            className="flex items-start gap-2 text-xs text-amber-700 dark:text-amber-400"
            data-testid="require-sso-no-fallback"
          >
            <AlertTriangle className="mt-0.5 h-3 w-3 shrink-0" />
            {t("settings.requireSso.noFallback")}
          </p>
        ) : (
          <p className="text-xs text-muted-foreground" data-testid="require-sso-fallback">
            {t("settings.requireSso.fallback")}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
