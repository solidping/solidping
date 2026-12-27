---
model: opus     # security-relevant output encoding of attacker-influenced text
effort: low
pr: own
---

# Pushover notifications insert check names, comments and failure text into HTML unescaped

## Problem

Found by the security scan of 2026-12-27 (finding N1). Severity: Low. Who can trigger it:

- the operator of a monitored endpoint whose own text reaches the failure reason, with no SolidPing account. For
  example a rejected SMTP greeting is quoted as is (`server/internal/checkers/checksmtp/checker.go:191`);
- an org member who can name a check or comment on an incident.

`PushoverSender.Send` always posts `html=1` (`server/internal/notifications/pushover.go:66`), so Pushover renders
the message as its HTML subset, links included. No value put in that message is escaped:

- `buildDownBody`, `buildResolvedBody` and `buildEscalatedBody`: the check name;
- `writePushoverCauseLines`: the failure reason and the degraded facts;
- `writePushoverRegionLine`: the region label;
- the comment, acknowledgment and reminder bodies (`commentPlainBody`, `ackPlainBody`, `unackPlainBody`,
  `reminderPlainBody`), which are plain text shared with other senders: comment text, author and actor names.

Spec 2026-11-28-01 fixed the same flaw in the chat senders. The other senders of HTML (Matrix, Google Chat,
Telegram) escape their values. Pushover was missed.

Impact: a value can add a link with a label of its choice to an alert the on-call person trusts, such as a link to
a look-alike sign-in page. This is a phishing aid. It gives no access by itself, and Pushover's HTML subset runs no
script. A harmless `<` or `&` in an error text can also make part of the message disappear.

Checked with a throwaway test on `buildContent`: a link in the failure reason and one in a comment both come out
unchanged in the message body.

## Proposal

1. In `server/internal/notifications/pushover.go`, escape every inserted value with `html.EscapeString` where it is
   inserted: check name, check type, cause, degraded fact labels and values, region title and text.
2. Escape the whole result of the shared plain-text bodies (comment, acknowledged, unacknowledged, reminder, the
   resolved lead sentence and the default update text) in `buildContent` / `buildResolvedBody`. Do not change the
   shared helpers: other senders use them as plain text.
3. Keep the `<b>` labels SolidPing adds on purpose.
4. Leave `title` alone: Pushover shows it as plain text, so escaping it would display entities.
5. Escape after any truncation, so that an entity is never cut in half.

## Tests

In `server/internal/notifications/pushover_test.go`, on the posted `message` value:

- An incident whose failure reason holds an HTML link: the message has no `<a`, and the text shows as entities.
  Fails before the fix. Repeat for the opened, reopened and escalated events.
- A comment, and an acknowledgment by an actor whose name holds markup: the same. Fails before the fix.
- A check name holding `<`, `>` and `&`: escaped once in `message` (no `&amp;lt;`), unchanged in `title`.
- Positive control: plain values are unchanged, the `<b>Check:</b>` and `<b>Cause:</b>` labels are still there and
  `html` is still `1`.

## To verify

- That Pushover decodes `&#39;` and `&#34;`, which `html.EscapeString` produces. Otherwise escape only `&`, `<` and
  `>`, plus the double quote as `&quot;`.
