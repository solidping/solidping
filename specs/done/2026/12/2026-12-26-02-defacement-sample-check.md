---
model: opus
effort: low
pr: own
---

# A ready-made "Website defacement" sample for the HTTP check

## Problem

A defaced page usually still answers `200`, so a plain HTTP check stays up. The HTTP check can already catch it, with a body assertion that refuses phrases like "hacked by", but nobody finds that out on their own, and nobody has the list of phrases at hand.

The idea comes from [sitewatcher](https://github.com/NikKurkov/sitewatcher) (MIT), which looks for 42 such phrases (`sitewatcher/data/deface_markers.txt`). Several of them would raise false alerts on normal pages, so its list cannot be taken as it is.

## Proposal

Add one entry to the default samples of the HTTP check (`GetSampleConfigs`, `server/internal/checkers/checkhttp/samples.go`). It then shows up in the **Load sample…** picker of the new-check form, with no new code in the checker, the API or the dashboard.

| Field | Value |
|---|---|
| Name | `Website defacement` |
| Slug | `http-website-defacement` |
| URL | `https://www.acme.com` |
| Period | 5 minutes |
| Expected status | `2XX` |
| `captureFailureResponse` | `true`, to keep the defaced page as evidence |
| `bodyAssertions` | an `and` group with one `not_contains` leaf per phrase, all with `ignoreCase` |

Do not set `SeedOnInstall`: it is an example to load, not a check to create on first boot.

### Phrases

`hacked by`, `h4cked by`, `hack3d by`, `h4ck3d by`, `defaced by`, `pwned by`, `0wned by`, `own3d by`, `greetz to`, `you have been hacked`, `site has been hacked`, `hackeado por`, `piraté par`, `diretas oleh`, `сайт взломан`

`site has been hacked` also covers "your site" and "website has been hacked".

Left out of sitewatcher's list, because normal pages use them:

- `exploited`, `ransomware`, `black hat`, `взломано`: ordinary words in news and security content.
- `free palestine`: a political opinion, not a sign of an attack.
- `isis`: also inside "crisis".
- `lulzsec`, `cyber army`, `ghost team`: names that articles and games mention.
- `contact us for recovery`, `pay ransom`, `your security is low`, `your security is weak`: plausible in ordinary text.

The rest of the list is rarer variants of the phrases kept. A longer list makes the form harder to read for little gain.

### Documentation

In the HTTP section of `web/docs/docs/features/check-types.md`, after the body assertions, add a short "Detect a defaced page" part, with the version that introduces the sample:

- how to load the sample, then replace the URL, the name and the slug;
- remove the phrases your own pages use: a news site or a security blog can legitimately write "hacked by";
- add a `contains` assertion on a text that is always on your page, such as the footer. It catches a page replaced with something no phrase list knows;
- what it does not see: text in an image, text added by JavaScript, phrases split by HTML tags or written with HTML entities, and pages other than the one checked.

## Decisions

- **A sample, not a check template.** Check templates (`check-templates.md`) are checks that belong to one organization, and nothing ships them with SolidPing. Samples ship with every instance, self-hosted included.
- **`bodyAssertions`, not `body_pattern_reject`.** The form does not show `body_pattern_reject`, so a user could neither see nor edit the phrases. With one leaf per phrase, each can be removed in the form, and the failed result shows which one matched.
- **No `contains` leaf in the sample.** Its value depends on the site, so a placeholder would put the check down until someone edits it. The documentation explains it instead.

## Out of scope

- A "defacement" check type, or a phrase list kept up to date by the server.
- Comparing the page with an earlier version of itself.

## Tests

In `server/internal/checkers/checkhttp/samples_test.go`:

- `TestAllDefaultSamplesValidate` covers the new sample without a change.
- Run the sample's config against a test server:
  - a normal page is up. It contains "crisis", "ransomware", "exploited" and "free palestine";
  - a page with `HaCkEd By acme` and a `200` is down, and the failed assertion is the one for `hacked by`;
  - a page with `САЙТ ВЗЛОМАН` is down (case folding outside ASCII).
- The sample is not seeded on first boot.

In `web/dash0/e2e/`, load the sample from the picker and check that the phrases show in the body assertion editor and are saved with the check.

## To verify

- Before settling the list, run the phrases against about 20 real home pages, news and security sites included. Drop any phrase that matches one of them, except `hacked by`, which stays and is covered by the documentation. This was not done for this spec: the session had no access to those sites.
