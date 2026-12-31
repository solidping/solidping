import { useState } from "react";
import { useTranslation } from "react-i18next";
import { AlertCircle, Loader2 } from "lucide-react";

import {
  useIdentityProviderMutations,
  type IdentityProviderConnection,
  type IdentityProviderScope,
  type IdentityProviderSettings,
} from "@/api/identity-provider";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { CollapsibleSection } from "@/components/ui/collapsible-section";
import { Input } from "@/components/ui/input";
import { PasswordInput } from "@/components/ui/password-input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  issuerOf,
  isPreset,
  PRESET_NAMES,
  presetInput,
  PRESETS,
  type Preset,
} from "@/lib/identity-provider";
import { Field } from "./field";
import { errorText, fieldProblems, type FieldProblem } from "./messages";

const CLAIMS = ["scopes", "emailClaim", "nameClaim"] as const;
const SERVER_CLAIMS = ["avatarClaim", "groupsClaim", "superAdminGroups", "orgAdminGroups"] as const;

type AdvancedField = (typeof CLAIMS)[number] | (typeof SERVER_CLAIMS)[number];

const PLACEHOLDERS: Partial<Record<Preset, string>> = {
  okta: "https://acme.okta.com",
  entra: "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0",
  keycloak: "https://sso.acme.com",
  other: "https://sso.acme.com",
};

/** Whether two sets of settings sign people in the same way. */
function sameSignIn(a: IdentityProviderSettings, b: IdentityProviderSettings): boolean {
  const keys = ["preset", "issuer", "clientId", ...CLAIMS, ...SERVER_CLAIMS] as const;
  return keys.every((key) => (a[key] ?? "") === (b[key] ?? ""));
}

/**
 * The settings of a provider. Saving goes straight to a test sign-in, unless
 * only the name or the date changed.
 */
export function ConnectionForm({
  scope,
  connection,
  onTest,
  onClose,
}: {
  scope: IdentityProviderScope;
  connection: IdentityProviderConnection;
  onTest: () => Promise<void>;
  /** Absent while there is nothing to go back to. */
  onClose?: () => void;
}) {
  const { t } = useTranslation(["identityProvider", "common"]);
  const { update, saveDraft } = useIdentityProviderMutations(scope);
  const saved = connection.draft?.settings ?? connection.settings;
  const savedPreset = isPreset(saved?.preset) ? saved.preset : saved ? "other" : "okta";

  const [name, setName] = useState(connection.name);
  const [preset, setPreset] = useState<Preset>(savedPreset);
  const [input, setInput] = useState(presetInput(savedPreset, saved?.issuer ?? ""));
  const [clientId, setClientId] = useState(saved?.clientId ?? "");
  const [clientSecret, setClientSecret] = useState("");
  const [secretExpiresOn, setSecretExpiresOn] = useState(saved?.secretExpiresOn ?? "");
  const [advanced, setAdvanced] = useState<Partial<Record<AdvancedField, string>>>(saved ?? {});
  const [problems, setProblems] = useState<Record<string, FieldProblem>>({});
  const [failure, setFailure] = useState<string>();
  const [busy, setBusy] = useState(false);

  const locked = (field: string) => connection.environment?.includes(field) ?? false;
  const help = (field: string, text?: string) =>
    locked(field) ? t("connection.environment") : text;
  const advancedFields: AdvancedField[] = scope.server ? [...CLAIMS, ...SERVER_CLAIMS] : [...CLAIMS];

  const settings: IdentityProviderSettings = {
    preset,
    issuer: locked("issuer") ? (saved?.issuer ?? "") : issuerOf(preset, input),
    clientId: clientId.trim(),
    secretExpiresOn,
    ...Object.fromEntries(advancedFields.map((field) => [field, (advanced[field] ?? "").trim()])),
  };
  const needsTest = !!connection.draft || !saved || !!clientSecret || !sameSignIn(settings, saved);

  const onSubmit = async () => {
    setProblems({});
    setFailure(undefined);
    setBusy(true);

    try {
      const changes = {
        ...(name.trim() !== connection.name && !locked("name") && { name: name.trim() }),
        ...(!needsTest && secretExpiresOn !== (saved.secretExpiresOn ?? "") && { secretExpiresOn }),
      };
      if (Object.keys(changes).length > 0) await update.mutateAsync(changes);

      if (needsTest) {
        await saveDraft.mutateAsync({ settings, clientSecret: clientSecret.trim() || undefined });
        // Leaves the page. When it cannot, the draft is saved and shown.
        await onTest();
      } else {
        onClose?.();
      }
    } catch (err) {
      const found = fieldProblems(err);
      setProblems(found);
      if (Object.keys(found).length === 0) setFailure(errorText(err));
      setBusy(false);
    }
  };

  const addressLabels: Record<Exclude<Preset, "google">, string> = {
    okta: t("connection.oktaAddress"),
    entra: t("connection.entraTenant"),
    keycloak: t("connection.keycloakAddress"),
    other: "Issuer",
  };

  return (
    <form
      className="max-w-xl space-y-4"
      data-testid="connection-form"
      onSubmit={(event) => {
        event.preventDefault();
        void onSubmit();
      }}
    >
      {failure && (
        <Alert variant="destructive" data-testid="connection-error">
          <AlertCircle className="h-4 w-4" />
          <AlertDescription>{failure}</AlertDescription>
        </Alert>
      )}

      <Field
        id="connection-name"
        label={t("connection.name")}
        help={help("name", t("connection.nameHelp"))}
        problem={problems.name}
      >
        <Input
          id="connection-name"
          value={name}
          maxLength={100}
          onChange={(event) => setName(event.target.value)}
          disabled={locked("name")}
          required
          data-testid="connection-name"
        />
      </Field>

      {locked("issuer") ? (
        <Field id="connection-issuer" label="Issuer" help={help("issuer")} problem={problems.issuer}>
          <Input
            id="connection-issuer"
            value={settings.issuer}
            disabled
            data-testid="connection-address"
          />
        </Field>
      ) : (
        <>
          <Field id="connection-provider" label={t("connection.provider")}>
            <Select
              value={preset}
              onValueChange={(value) => {
                setPreset(value as Preset);
                setInput(presetInput(value as Preset, value === saved?.preset ? saved.issuer : ""));
              }}
            >
              <SelectTrigger id="connection-provider" data-testid="connection-provider">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {PRESETS.map((option) => (
                  <SelectItem
                    key={option}
                    value={option}
                    data-testid={`connection-provider-${option}`}
                  >
                    {option === "other" ? t("connection.otherProvider") : PRESET_NAMES[option]}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>

          {preset !== "google" && (
            <Field
              id="connection-issuer"
              label={addressLabels[preset]}
              help={
                preset !== "other" &&
                settings.issuer && <span className="break-all">Issuer: {settings.issuer}</span>
              }
              problem={problems.issuer}
            >
              <Input
                id="connection-issuer"
                value={input.address}
                onChange={(event) => setInput({ ...input, address: event.target.value })}
                placeholder={PLACEHOLDERS[preset]}
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                required
                data-testid="connection-address"
              />
            </Field>
          )}

          {preset === "keycloak" && (
            <Field id="connection-realm" label={t("connection.realm")}>
              <Input
                id="connection-realm"
                value={input.realm}
                onChange={(event) => setInput({ ...input, realm: event.target.value })}
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                data-testid="connection-realm"
              />
            </Field>
          )}
        </>
      )}

      <Field
        id="connection-client-id"
        label="Client ID"
        help={help("clientId")}
        problem={problems.clientId}
      >
        <Input
          id="connection-client-id"
          value={clientId}
          onChange={(event) => setClientId(event.target.value)}
          disabled={locked("clientId")}
          autoComplete="off"
          spellCheck={false}
          required
          data-testid="connection-client-id"
        />
      </Field>

      <Field
        id="connection-client-secret"
        label="Client secret"
        help={help("clientSecret", saved ? t("connection.secretKept") : undefined)}
        problem={problems.clientSecret}
      >
        <PasswordInput
          id="connection-client-secret"
          value={clientSecret}
          onChange={(event) => setClientSecret(event.target.value)}
          disabled={locked("clientSecret")}
          autoComplete="new-password"
          data-testid="connection-client-secret"
        />
      </Field>

      <Field
        id="connection-expires-on"
        label={t("connection.secretExpiresOn")}
        help={t(scope.server ? "connection.serverSecretExpiresOnHelp" : "connection.secretExpiresOnHelp")}
        problem={problems.secretExpiresOn}
      >
        <Input
          id="connection-expires-on"
          type="date"
          className="w-full sm:w-48"
          value={secretExpiresOn}
          onChange={(event) => setSecretExpiresOn(event.target.value)}
          data-testid="connection-expires-on"
        />
      </Field>

      <CollapsibleSection
        title={t("connection.advanced")}
        defaultOpen={advancedFields.some((field) => !!problems[field])}
        customized={advancedFields.some((field) => !!advanced[field])}
        data-testid="connection-advanced"
      >
        {advancedFields.map((field) => (
          <Field
            key={field}
            id={`connection-${field}`}
            label={t(`fields.${field}`)}
            help={help(field, t(`help.${field}`))}
            problem={problems[field]}
          >
            <Input
              id={`connection-${field}`}
              value={advanced[field] ?? ""}
              onChange={(event) => setAdvanced({ ...advanced, [field]: event.target.value })}
              disabled={locked(field)}
              spellCheck={false}
              data-testid={`connection-${field}`}
            />
          </Field>
        ))}
      </CollapsibleSection>

      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy} data-testid="connection-save">
          {busy && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
          {needsTest ? t("connection.saveAndTest") : t("common:save")}
        </Button>
        {onClose && (
          <Button
            type="button"
            variant="outline"
            onClick={onClose}
            disabled={busy}
            data-testid="connection-cancel"
          >
            {t("common:cancel")}
          </Button>
        )}
      </div>
    </form>
  );
}
