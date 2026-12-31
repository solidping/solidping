import { describe, expect, it } from "vitest";

import { issuerOf, presetInput, type Preset } from "./identity-provider";

const TENANT = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0";

describe("issuerOf", () => {
  it.each<[string, Preset, string, string, string]>([
    ["an Okta address", "okta", "https://acme.okta.com", "", "https://acme.okta.com"],
    ["without its scheme", "okta", "acme.okta.com/", "", "https://acme.okta.com"],
    ["the Okta console", "okta", "https://acme-admin.okta.com", "", "https://acme.okta.com"],
    ["an Okta authorization server", "okta", "https://acme.okta.com/oauth2/default", "", "https://acme.okta.com/oauth2/default"],
    ["an Entra tenant", "entra", ` ${TENANT} `, "", `https://login.microsoftonline.com/${TENANT}/v2.0`],
    ["an Entra issuer", "entra", `https://login.microsoftonline.com/${TENANT}/v2.0`, "", `https://login.microsoftonline.com/${TENANT}/v2.0`],
    ["no Entra tenant", "entra", "", "", ""],
    ["Google", "google", "", "", "https://accounts.google.com"],
    ["a Keycloak realm", "keycloak", "sso.acme.com/", "staff", "https://sso.acme.com/realms/staff"],
    ["a Keycloak issuer", "keycloak", "https://sso.acme.com/realms/staff", "", "https://sso.acme.com/realms/staff"],
    ["no Keycloak realm", "keycloak", "https://sso.acme.com", "", ""],
    ["another issuer, with its slash", "other", "https://acme.eu.auth0.com/", "", "https://acme.eu.auth0.com/"],
  ])("%s", (_name, preset, address, realm, issuer) => {
    expect(issuerOf(preset, { address, realm })).toBe(issuer);
  });
});

describe("presetInput", () => {
  it.each<[Preset, string]>([
    ["okta", "https://acme.okta.com"],
    ["entra", `https://login.microsoftonline.com/${TENANT}/v2.0`],
    ["google", "https://accounts.google.com"],
    ["keycloak", "https://sso.acme.com/auth/realms/my%20staff"],
    ["other", "https://acme.eu.auth0.com/"],
  ])("gives back the issuer of %s", (preset, issuer) => {
    expect(issuerOf(preset, presetInput(preset, issuer))).toBe(issuer);
  });
});
