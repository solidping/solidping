import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useDeploymentMode } from "@/api/public-config";
import type { CheckTypeModule } from "./index";
import type { CheckConfig, CheckTypeFieldsProps, FieldErrors } from "./common";
import { getConfigField, validationMessage } from "./common";
import { useCheckFormFields } from "./context";

export const WEB_RISK = "google-web-risk";
export const VIRUSTOTAL = "virustotal";

// Brand names, not translated.
const WEB_RISK_NAME = "Google Web Risk";
const VIRUSTOTAL_NAME = "VirusTotal";

const DOCS = "https://docs.solidping.io/features/check-types";
const VIRUSTOTAL_SOURCE = "https://docs.virustotal.com/reference/urls-analyse";

export interface ReputationState {
  url: string;
  // "" is the default provider (Google Web Risk). A stored explicit value is
  // kept, so that saving does not change the config.
  provider: string;
  // The provider the stored key belongs to; never sent.
  storedProvider: string;
  apiKey: string;
  minDetections: string;
}

export const reputationModule: CheckTypeModule<ReputationState> = {
  types: ["reputation"],
  ownedKeys: ["url", "provider", "apiKey", "minDetections"],
  fromConfig: (config) => ({
    url: getConfigField(config, "url"),
    provider: getConfigField(config, "provider"),
    storedProvider: getConfigField(config, "provider") || WEB_RISK,
    apiKey: getConfigField(config, "apiKey"),
    minDetections: getConfigField(config, "minDetections"),
  }),
  toConfig: (state) => {
    const cfg: CheckConfig = {};
    const errors: FieldErrors = [];
    if (state.url.trim()) cfg.url = state.url.trim();
    else errors.push({ name: "url", message: validationMessage("urlRequired") });
    if (state.provider) cfg.provider = state.provider;
    // An empty key on an existing check keeps the stored one (configPrivateKeys).
    if (state.apiKey) cfg.apiKey = state.apiKey.trim();
    else errors.push({ name: "apiKey", message: validationMessage("apiKeyRequired") });
    if (state.provider === VIRUSTOTAL && state.minDetections) {
      cfg.minDetections = parseInt(state.minDetections, 10);
    }
    return { config: cfg, errors };
  },
  Fields: ReputationFields,
};

function ReputationFields({ state, onChange }: CheckTypeFieldsProps<ReputationState>) {
  const { t } = useTranslation("checks");
  const { configPrivateKeys } = useCheckFormFields();
  const selfHosted = useDeploymentMode() === "self-hosted";
  const provider = state.provider || WEB_RISK;
  const isVirusTotal = provider === VIRUSTOTAL;
  // A stored key only serves the provider it was entered for.
  const hasStoredKey =
    (configPrivateKeys?.includes("apiKey") ?? false) && provider === state.storedProvider;

  return (
    <>
      <div className="space-y-2">
        <Label htmlFor="url">{t("reputation.url")}</Label>
        <Input
          id="url"
          type="text"
          placeholder="https://www.example.com/"
          value={state.url}
          onChange={(e) => onChange({ ...state, url: e.target.value })}
          data-testid="reputation-url-input"
        />
        <p className="text-xs text-muted-foreground">{t("reputation.urlHelp")}</p>
      </div>
      {(selfHosted || isVirusTotal) && (
        <div className="space-y-2">
          <Label htmlFor="provider">{t("reputation.provider")}</Label>
          <Select
            value={provider}
            onValueChange={(value) => onChange({ ...state, provider: value, apiKey: "" })}
          >
            <SelectTrigger id="provider" data-testid="reputation-provider-select">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={WEB_RISK}>{WEB_RISK_NAME}</SelectItem>
              <SelectItem value={VIRUSTOTAL}>{VIRUSTOTAL_NAME}</SelectItem>
            </SelectContent>
          </Select>
        </div>
      )}
      {isVirusTotal && (
        <p
          className="text-xs text-amber-600 dark:text-amber-500"
          data-testid="reputation-virustotal-notice"
        >
          {t("reputation.virusTotalNotice")}{" "}
          <a
            href={VIRUSTOTAL_SOURCE}
            target="_blank"
            rel="noreferrer"
            className="underline"
            data-testid="reputation-virustotal-source-link"
          >
            {t("reputation.source")}
          </a>
        </p>
      )}
      <div className="space-y-2">
        <Label htmlFor="apiKey">{t("reputation.apiKey")}</Label>
        <Input
          id="apiKey"
          type="password"
          autoComplete="off"
          placeholder={hasStoredKey ? "••••••••" : ""}
          value={state.apiKey}
          onChange={(e) => onChange({ ...state, apiKey: e.target.value })}
          data-testid="reputation-api-key-input"
        />
        <p className="text-xs text-muted-foreground">
          {t(isVirusTotal ? "reputation.virusTotalKeyHelp" : "reputation.googleKeyHelp")}{" "}
          <a
            href={`${DOCS}${isVirusTotal ? "#site-reputation-virustotal" : "#site-reputation-key"}`}
            target="_blank"
            rel="noreferrer"
            className="underline"
            data-testid="reputation-key-docs-link"
          >
            {t("reputation.keyDocs")}
          </a>
        </p>
      </div>
      {isVirusTotal ? (
        <div className="space-y-2">
          <Label htmlFor="minDetections">{t("reputation.minDetections")}</Label>
          <Input
            id="minDetections"
            type="number"
            min={1}
            max={20}
            placeholder="2"
            value={state.minDetections}
            onChange={(e) => onChange({ ...state, minDetections: e.target.value })}
            data-testid="reputation-min-detections-input"
          />
          <p className="text-xs text-muted-foreground">{t("reputation.minDetectionsHelp")}</p>
        </div>
      ) : (
        <p className="text-xs text-muted-foreground" data-testid="reputation-google-notice">
          {t("reputation.googleSentNotice")}
        </p>
      )}
    </>
  );
}
