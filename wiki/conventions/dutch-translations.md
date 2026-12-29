# Dutch translations (nl)

Read when translating a dash0, status0 or server string into Dutch, or when a
Dutch string is reported as wrong. General i18n rules (locale parity, the
identical-value test, the untranslated-JSX lint rule) are in
[dash0-translations.md](dash0-translations.md); this page holds what is
specific to Dutch.

Dutch ships as a single catalog (`nl`). `nl-NL`, `nl-BE` and a bare `nl` all
resolve to `nl`. The mobile apps, the ESP32 display and the website use the
same words.

## Address, tone and typography

- **Register:** informal `je` / `jij` / `jouw`, never `u`. Friendly and direct,
  no exclamation marks.
- **Buttons:** the infinitive (`Opslaan`, `Verwijderen`, `Check aanmaken`).
  Instructions in a sentence use the imperative (`Kies een regio`).
- **Sentence case everywhere**, as in `en`.
- **Compounds are one word**, with a hyphen after an abbreviation or a brand:
  `statuspagina`, `checktype`, `API-token`, `Slack-kanaal`.
- **Quotes:** ‘single curly’. **Apostrophe:** `’` (`regio’s`, `SLO’s`).
- **Dashes:** no em dash. Use a colon, a comma or a new sentence.
- **Ellipsis:** one character `…`.
- **Numbers:** decimal comma, dot for thousands (`99,95%`, `10.000`), no space
  before `%`. Never hand-format a date or a number that has a placeholder.
- **Units:** `d`, `u` (hours), `min`, `s`, separated from the number by a space.
- **Failures:** "Failed to X" is `Kan X niet …` (`Kan de check niet opslaan`).

## Plurals

`Intl.PluralRules("nl")` produces **one / other**, the same two leaves as
English, in dash0, status0 and the server catalogs. After a number, `uur` and
`jaar` stay singular (`2 uur`, `5 jaar`); `dagen`, `weken`, `minuten` do not.

## Incident publication templates

The strings of `server/internal/handlers/incidentpublications/templates.go`
(with `%s` in place of `{{name}}`),
`web/dash0/src/locales/nl/incidents.json` (`generated.publication`) and
`web/status0/src/locales/nl/status.json` (`publication`) must be identical.
Change the three together.

## Status and incident labels (exact, reuse everywhere)

| English | Dutch |
|---|---|
| Operational / Up | Operationeel |
| Degraded | Verminderd (`werkt verminderd` in a sentence) |
| Partial outage | Gedeeltelijke storing |
| Outage | Storing |
| Down | Down |
| Under maintenance | In onderhoud |
| Scheduled maintenance | Gepland onderhoud |
| Warning | Waarschuwing |
| Validating | Wordt getest |
| Unknown | Onbekend |
| No data | Geen gegevens (short label: Geen data) |
| Timeout | Time-out |
| Error | Fout |
| Investigating | In onderzoek |
| Identified | Oorzaak gevonden |
| Monitoring | Onder observatie |
| Resolved | Opgelost |
| Minor / major / critical | Klein / Ernstig / Kritiek |

## Terminology (use these consistently in all files)

| English | Dutch |
|---|---|
| check, check group, check type | check, checkgroep, checktype |
| failing checks | falende checks |
| parent check, dependency | bovenliggende check, afhankelijkheid |
| assertion (check) | voorwaarde |
| probe | meting |
| run (n.) | uitvoering |
| response time | reactietijd |
| uptime, availability | uptime, beschikbaarheid |
| incident | incident |
| relapse, relapsed | terugval, teruggevallen |
| acknowledge, unacknowledge | bevestigen, bevestiging intrekken |
| snooze | snoozen |
| alert, notification | alert, melding |
| notification method | meldingsmethode |
| page (v.), page (n.) | oproepen, oproep |
| on-call, on-call schedule | oproepdienst, oproeprooster |
| escalation policy | escalatiebeleid |
| maintenance window | onderhoudsvenster |
| status page, section, component | statuspagina, sectie, onderdeel |
| custom domain | eigen domein |
| SLO objective, target | doelstelling, doel |
| error budget, burn rate | foutbudget, verbruikssnelheid |
| region | regio |
| private location | privélocatie |
| agent, worker, runner | agent, worker, runner |
| enroll, enrollment token | aanmelden, aanmeldtoken |
| sealing key, re-seal | verzegelingssleutel, opnieuw verzegelen |
| rotate, revoke (a key) | vervangen, intrekken |
| secret, credentials | geheim, inloggegevens |
| sign in / sign out / sign up | inloggen / uitloggen / registreren |
| passkey | passkey |
| two-factor authentication | tweestapsverificatie |
| owner / admin / user / viewer | eigenaar / beheerder / gebruiker / lezer |
| super admin | superbeheerder |
| plan, usage, entitlements | abonnement, verbruik, rechten |
| retention | bewaartermijn |
| discovery, inventory | Ontdekken, inventaris |
| audit log, access review, evidence | auditlog, toegangscontrole, bewijs |
| template, channel, delivery | sjabloon, kanaal, bezorging |
| job, event | taak, gebeurtenis |
| clone | dupliceren |

## Quoted by other repositories

Two dashboard labels are quoted word for word elsewhere. Change them together:

- `Geen vervaldatum` (token expiry) is quoted by the ESP32 display's setup text.
- `Wachtwoord vergeten?` (login page) is quoted by the Android app.

## What stays in English (identical-allowlist)

Brands, protocols and formats, and the loanwords Dutch IT people use: check,
incident, uptime, downtime, down, dashboard, status, token, webhook, widget,
badge, label, worker, runner, runbook, post-mortem. An entry belongs in the
allowlist only when the Dutch value is right as it is, never to skip a string.

Account email copy is pinned in
`server/internal/handlers/emailpreview/locale_account_test.go`; subscriber copy
in `server/internal/handlers/statussubscribers/locale_subscriber_test.go`.
