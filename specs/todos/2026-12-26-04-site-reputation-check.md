---
model: sonnet
effort: high
---

# No check tells you that Google flags your site as dangerous

## Source

Requested by the maintainer after a look at [sitewatcher](https://github.com/NikKurkov/sitewatcher)
(MIT), whose `malware` check reads a site's VirusTotal report
(`sitewatcher/checks/malware_scan.py`). We take the idea, not the code.

## Problem

- A hacked site often keeps answering 200 with a valid certificate, so every check stays up. Meanwhile
  browsers may show a full-page red warning instead of the site, and the owner hears about it from
  visitors.
- `dnsbl` does not cover it: it looks up IP addresses on mail blocklists, not web pages.
- Uptime.com has a daily "Malware / Virus" check, against the Google and Yandex Safe Browsing lists
  ([docs](https://support.uptime.com/hc/en-us/articles/360001310925-Malware-Virus-Check-Basics)). Our
  importer skips it (`importers/mapping.md:339`), so a migrating customer loses it.

## Provider

Terms and prices read on 2026-12-26:

| Provider | Commercial use | Limits and price |
|---|---|---|
| VirusTotal public API | **No**: "must not be used in commercial products or services", nor "in business workflows that do not contribute new files" ([source](https://docs.virustotal.com/reference/public-vs-premium-api)) | 500 requests a day, 4 a minute. Commercial use needs the premium API |
| Google Safe Browsing | **No**: "for non-commercial use only" ([source](https://developers.google.com/safe-browsing/reference/Appropriate.Usage)); it points commercial users to Web Risk | - |
| URLhaus (abuse.ch) | Commercial use "may require a paid subscription" ([source](https://urlhaus.abuse.ch/api/)) | Lists only URLs that distribute malware, not phishing |
| **Google Web Risk**, Lookup API | **Yes**, it is the commercial version of Safe Browsing | [Free up to 100,000 lookups a month](https://cloud.google.com/web-risk/pricing), then $0.50 per 1,000. [6,000 a minute](https://docs.cloud.google.com/web-risk/quotas) per project |

**Google Web Risk is the default, on every server. VirusTotal is a second choice on self-hosted servers
only**, with the user's own key (added after the maintainer asked for it, 2026-12-27).

- Hosted SolidPing is a commercial service, so it must not call the VirusTotal public API, whoever owns the
  key.
- On a self-hosted server the user calls VirusTotal themselves, under the terms they accepted with their key.
  A personal site is fine with a free key. A company watching its business site needs a premium key, and the
  form and the docs say so. We cannot tell the two kinds of key apart, so we do not try.

With Web Risk, at one run every 6 hours a check makes about 120 lookups a month, so a free key covers about 830 checks
run from one region.

## Proposal

A check type `reputation`, labelled "Site reputation". Model the package on
`server/internal/checkers/checkpterodactyl/` (HTTP API plus a secret key).

### 1. Config

| Field | Required | Notes |
|---|---|---|
| `url` | yes | Page to look up. A bare host becomes `https://<host>/` |
| `provider` | no | `google-web-risk` (default) or `virustotal` |
| `apiKey` | yes | Key of that provider: a Google Cloud API key with the Web Risk API enabled, or a VirusTotal key. Secret (`SecretFields`), accepts `${param:…}` and `${env:…}` |
| `minDetections` | no | VirusTotal only: how many engines must flag the page before the check is down. 1 to 20, default 2 |
| `timeout` | no | Default 10s, max 30s |

- `provider` is a target field (`TargetFields`): changing it must ask for the key again, so that a key is
  never sent to the other provider.
- `provider: virustotal` is refused when `deployment.mode` is `saas`, for private locations too, with an error
  on the `provider` field. Do it next to the other deployment-mode check in `handlers/checks/validate.go`, so
  that create, update, import, config as code and MCP all get it. `sp checks validate` is offline and cannot
  know the mode: it accepts the value.
- The URL is sent to the provider. Reject one that carries credentials, a `${…}` reference, a private or
  loopback IP address, or a host without a dot (`localhost`, `nas`). Say why in the field error.
- Metadata: labels `safe`, `standalone`, `category: security`, minimum period 1h, default 6h. No tunnel
  and no `ipVersion`.
- Default name `<host> reputation`, slug `reputation-<host>`.

### 2. Google Web Risk lookup

`GET https://webrisk.googleapis.com/v1/uris:search?uri=<url>&threatTypes=MALWARE&threatTypes=SOCIAL_ENGINEERING&threatTypes=UNWANTED_SOFTWARE`

- Send the key in the `X-Goog-Api-Key` header, never in the query: a Go network error prints the URL, and
  that text is stored in the result.
- Go through `checkerdef.HTTPTransportFor`, like every HTTP checker, and cap the response size. The API
  base URL is an unexported field of the checker that tests override. It is not configurable.
- An empty object (`{}`) means that the page is on no list. A listed page gives
  `{"threat": {"threatTypes": [...], "expireTime": "..."}}`.
- No cache: one lookup per run is affordable. Never reuse an answer past its `expireTime`.

### 3. Google Web Risk result

| Answer | Status | Why |
|---|---|---|
| `{}` | up | |
| At least one threat type | down | |
| 400, 401 or 403 | error | The key is wrong, restricted, or the API or billing is off. Only the user can fix it |
| 429, 5xx, timeout, network failure, unreadable body | **warning** | We could not check. This must not open a "your site is dangerous" incident |

- The body of a Google error goes into the output only as its `status` and `message`, with the key masked.
- Output: `url`, `provider: "google-web-risk"`, `threat_types`, `expire_time`, and `message` or `error`.
- Google's [rules for warnings](https://docs.cloud.google.com/web-risk/docs/user-warnings) apply to every
  place that shows a listing. The wording must stay uncertain ("possible", "may be"), and must include
  "Advisory provided by Google" linked to `https://docs.cloud.google.com/web-risk/docs/advisory`. The
  text for a listed page:

  > acme.com may be unsafe: Google lists it for possible phishing. Advisory provided by Google:
  > https://docs.cloud.google.com/web-risk/docs/advisory

  Threat names: `MALWARE` "possible malware", `SOCIAL_ENGINEERING` "possible phishing",
  `UNWANTED_SOFTWARE` "possible unwanted software".

### 4. VirusTotal (self-hosted only)

- `GET https://www.virustotal.com/api/v3/urls/<id>` with the key in the `x-apikey` header. `<id>` is the URL
  in unpadded base64url. Judge `last_analysis_stats`.
- VirusTotal answers with its last stored analysis, which can be months old. When there is none (404), or
  when it is older than 24 hours, the run also asks for a new one (`POST /api/v3/urls`, or
  `POST /api/v3/urls/<id>/analyse`) and does not wait: the next run reads it. A run is at most 2 requests, so a
  free key (500 a day, 4 a minute) covers about 60 checks every 6 hours, if they do not all run at once.

| Answer | Status |
|---|---|
| No `malicious`, no `suspicious` | up |
| `malicious` at least `minDetections` | down |
| Fewer `malicious` than that, or only `suspicious` | warning: a single engine is often wrong |
| 404, analysis requested | warning, "first analysis requested" |
| 401 or 403 | error |
| 429, 5xx, timeout, network failure, unreadable body | warning |

- A refused or failed request for a new analysis does not change the status. It is noted in the output.
- Output: the common keys, plus `malicious`, `suspicious`, `engines_total`, `analysis_date` and `report_url`
  (`https://www.virustotal.com/gui/url/<id>`). No Google wording or attribution here: Google's rules forbid
  it on other sources.
- The message gives the count and the source: "acme.com may be unsafe: 4 of 90 VirusTotal engines flag it."

### 5. Open the incident on the first listed result

With the default confirmation period (120 seconds) an incident opens on the second failing run, so 6 hours
late here. A list lookup does not blip, and what may blip is a warning.

- Add `DefaultConfirmationPeriod *time.Duration` to `CheckTypeMeta` (nil: today's default), set to 0 for
  `reputation`. Apply it on create when the request omits `confirmationPeriodSeconds`, next to
  `defaultPeriodForType` (`handlers/checks/service.go`).
- Every create path must agree: API, config as code, importers, MCP. The dashboard form must show the
  type's default instead of sending 120.
- Do not change `dnsbl`, `ssl` or `domain` here, although the first may deserve the same.

### 6. Dashboard

- The provider choice shows only on self-hosted servers. Read the mode with
  `useDeploymentMode` (`web/dash0/src/api/public-config.ts`).
- With VirusTotal selected, the form says: "The free VirusTotal key is for personal, non-commercial use.
  Use a premium key to monitor a business site. VirusTotal adds the address to its dataset, so do
  not use one that contains anything confidential." ([source](https://docs.virustotal.com/reference/urls-analyse))
- Form: URL, API key (as in `form/types/game.tsx`, with the stored-key placeholder) and a line of help that
  links to the docs section on getting a key. For Google, say there that the URL is sent to it, and show the notice
  Google requires before a user turns the protection on: "some risky sites may not be identified, and some
  safe sites may be identified in error."
- Result card: nothing listed, or the threat types with the advisory link. Reuse the badges of
  `dnsbl-card.tsx`.
- Strings in every locale of `web/dash0/src/locales/`.

### 7. Registration, importer and docs

- Follow "Adding New Checkers" in `server/internal/checkers/AGENTS.md`, including the generated schema, the
  OpenAPI `type` enums and client, and the advertised count (50 becomes 51). No `SeedOnInstall` sample: it
  needs a key.
- Uptime.com importer: `MALWARE` stays skipped, because the key is required and is not in the export. Its
  warning now says to create a "Site reputation" check with a Google Web Risk key. Update `mapping.md` and
  `migrate/from-uptime-com.md`.
- `check-types.md`: a "Site reputation" section with the version that ships it. It explains how to get a
  key (project, billing, enable the API, restrict the key to Web Risk), the status table, the free quota and
  what several regions cost (each region makes its own lookup, for the same answer: use one). It also says
  what the check does not do: it does not scan the site, and a clean home page does not prove that every
  page is clean. Update the French page.
- `wiki/conventions/checker-config.md`: the config table.

## Not in this delivery

- A server-wide key that spares hosted users from getting one (question 1).
- VirusTotal on hosted SolidPing, even with a premium key, and Yandex.
- Looking up many pages of a site. The `crawl` check could do it later.
- Web Risk's extended coverage list and its Submission API.

## Tests

- Checker, against an `httptest` server: `{}` is up; one and several threat types are down with the exact
  wording and the advisory link; 400, 401 and 403 are errors; 429, 500, a timeout, a refused connection,
  HTML and oversized bodies are warnings. The request carries the three threat types and the escaped URL.
- VirusTotal, against an `httptest` server: every row of its table, `minDetections` at 1 and 2, a fresh
  analysis makes one request, an old or missing one makes two, a failed new analysis keeps the status, and the
  Google advisory text never appears.
- `provider: virustotal` is refused in SaaS mode on create, update and import, private regions included, and
  accepted on a self-hosted server. Switching the provider without a new key is refused.
- The key appears in no output, error or diagnostic, for every failure above, and is not in the request URL.
- Config: bare host, credentials, `${param:…}` in the URL, `127.0.0.1`, `192.168.1.10`, `localhost`,
  missing key, timeout bounds, defaults for name and slug.
- Egress: the guard applies to the lookup.
- Confirmation: a `reputation` check created without a confirmation period gets 0 through each create path
  and opens its incident on the first listed result; an explicit value wins; an `http` check still gets 120.
- Importer: the `MALWARE` warning names the new type.
- Playwright: create the check, reopen it, the key is not echoed and saving keeps it.

## To verify

- The Google Cloud [service terms](https://cloud.google.com/terms/service-terms) have no extra restriction
  on Web Risk. The page was too long to be read in full while writing this spec.
- `X-Goog-Api-Key` works on `uris:search`. Google's examples use the `key` query parameter.
- Whether a lookup of `https://acme.com/` matches when only `https://acme.com/blog/x` is listed. The docs do
  not say. The expected answer is no, and the docs section above depends on it.

- VirusTotal: that the free key may call the two "new analysis" requests. Their documentation does not say.

These need real keys, one per provider. Try a clean site, a Google test page that is listed on purpose, and a wrong key.

## Open questions

1. **Should hosted users need their own Google key?** Getting one takes a Google Cloud project with billing, which
   will stop many of them. A key of ours would cost little: about $0.06 a month per check beyond the free
   quota. It would also make us answerable for the use of that key, and private locations could not use it.
   Recommended: own key only in this version, then decide on ours from the demand and once the terms above
   are confirmed.
2. **Is a listing down or only a warning?** Recommended: down. A browser that blocks the page is an outage
   for visitors, and a warning opens no incident.
