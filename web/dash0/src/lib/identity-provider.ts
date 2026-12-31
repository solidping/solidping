/**
 * The providers offered on the "Identity provider" page (spec 2026-12-31-01).
 * Each asks for the one value that differs, and the issuer is built from it.
 */
export const PRESETS = ["okta", "entra", "google", "keycloak", "other"] as const;

export type Preset = (typeof PRESETS)[number];

/** Product names, the same in every language. "other" is translated. */
export const PRESET_NAMES: Record<Exclude<Preset, "other">, string> = {
  okta: "Okta",
  entra: "Microsoft Entra ID",
  google: "Google Workspace",
  keycloak: "Keycloak",
};

/** What a preset asks for instead of the issuer. */
export interface PresetInput {
  /** The Okta or Keycloak address, the Entra ID tenant, or the issuer. */
  address: string;
  /** Keycloak only. */
  realm: string;
}

const GOOGLE_ISSUER = "https://accounts.google.com";
const ENTRA_ISSUER = /^https:\/\/login\.microsoftonline\.com\/([^/]+)\/v2\.0\/?$/i;
const KEYCLOAK_ISSUER = /^(.+)\/realms\/([^/]+)\/?$/;

export function isPreset(value: string | undefined): value is Preset {
  return PRESETS.includes(value as Preset);
}

/** An address typed or pasted without its scheme gets https. */
function withScheme(address: string): string {
  const value = address.trim();
  if (!value || /^[a-z][a-z0-9+.-]*:\/\//i.test(value)) return value;
  return `https://${value}`;
}

const withoutSlash = (value: string) => value.replace(/\/+$/, "");

/** The issuer of a preset. An issuer pasted in the address field is kept. */
export function issuerOf(preset: Preset, { address, realm }: PresetInput): string {
  const value = address.trim();

  switch (preset) {
    case "google":
      return GOOGLE_ISSUER;
    case "entra":
      if (!value) return "";
      return ENTRA_ISSUER.test(value) ? value : `https://login.microsoftonline.com/${value}/v2.0`;
    case "okta": {
      // The console is at acme-admin.okta.com, the issuer at acme.okta.com.
      const base = withoutSlash(withScheme(value)).replace(/-admin(\.okta[a-z-]*\.[a-z.]+)$/i, "$1");
      return base;
    }
    case "keycloak": {
      const base = withoutSlash(withScheme(value));
      if (!base || KEYCLOAK_ISSUER.test(base)) return base;
      return realm.trim() ? `${base}/realms/${encodeURIComponent(realm.trim())}` : "";
    }
    case "other":
      // Not trimmed of its slash: some providers have one in their issuer.
      return withScheme(value);
  }
}

/** The reverse of issuerOf, to edit saved settings. */
export function presetInput(preset: Preset, issuer: string): PresetInput {
  if (preset === "entra") {
    return { address: ENTRA_ISSUER.exec(issuer)?.[1] ?? issuer, realm: "" };
  }

  if (preset === "keycloak") {
    const [, address, realm] = KEYCLOAK_ISSUER.exec(issuer) ?? [];
    if (address && realm) return { address, realm: decodeURIComponent(realm) };
  }

  return { address: preset === "google" ? "" : issuer, realm: "" };
}
