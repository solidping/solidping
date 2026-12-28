---
model: opus
effort: low
pr: batch
---

# The check form's list of unsaved changes shows typed values as page text, so the session replay records them

## Problem

Found by the security scan of 2026-12-28 (finding N1). Severity: Low. It needs analytics to be enabled and accepted by the visitor. Nobody attacks anything: a member who edits an existing check opens the "N changes" list, and whoever reads the PostHog project can then read the values. The code came with #1898 and is in no release yet (v0.79.0 is pending).

- The replay keeps page text, and masks every value typed into a form field (`maskAllInputs`, `web/dash0/src/lib/analytics.ts:22-37` and `:385`). A credential shown as text must sit under `ph-no-capture` (`web/dash0/src/lib/no-capture.ts`).
- The new list turns the typed values into page text: `ChangeList` prints `change.before` and `change.after` in plain `<div>`s (`web/dash0/src/components/shared/form-section-bar.tsx`, `ChangeList`). Nothing there carries `ph-no-capture`.
- `configChanges` (`web/dash0/src/components/checks/form/check-form-changes.ts:85-120`) hides a value when its key is in the type's `secretFields` or matches the `SECRET_KEY` pattern. Two kinds of values pass both:
  - `delivery_to` of an SMTP check, the tokenized inbound address of an email check. The server lists it in `redactedConfigKeys` (`server/internal/handlers/checks/service.go:5020`), and the detail page already keeps it out of the replay (`specs/done/2026/11/2026-11-16-02-replay-mask-check-config-tokens.md`). `mail.tsx:389-395` does the same inside this very form.
  - The plain `headers` of an HTTP check, where people do put an `Authorization` value, and other free values such as a request body or a URL.
- Checked with a throwaway unit test: `checkFormChanges` returns the `delivery_to` address and the value of an `Authorization` header in clear, old value included.

Showing the values to the person who edits the check is fine, the form shows them too. Only the recording is the problem.

## Proposal

1. In `ChangeList` (`web/dash0/src/components/shared/form-section-bar.tsx`), put `NO_CAPTURE_CLASS` on the elements that hold the old and the new value, for every change. These are typed values, so they follow the rule of `maskAllInputs`, not a list of keys that a new field could miss. The label of the field and "edited" stay readable in the replay.
2. Leave `SECRET_KEY` and `secretFields` as they are: they keep secrets off the screen, which is another goal.
3. Say it in the comment of `ChangeList`, in the header of `web/dash0/src/lib/analytics.ts`, and in the `FormSectionBar` entry of `web/dash0/src/routes/orgs/$org/design-reference.tsx`: a component that prints typed values as text blocks them from the replay.

## Tests

- A new `web/dash0/src/components/shared/form-section-bar.test.tsx` (or the existing one if there is one by then), with the list opened:
  - the old and the new value of a change are inside an element with the class `ph-no-capture`. This fails before the fix;
  - positive control: the label of the same change is in the list and outside any `ph-no-capture` element, and both values are still displayed to the user.
- `web/dash0/src/components/checks/form/check-form-changes.test.ts`: a changed `delivery_to` is still reported with its two values, so that the masking above is what protects it.

## To verify

- Whether another component added since #1898 prints values taken from the form's state as text.
