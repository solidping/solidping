---
model: opus
effort: high
pr: own
automerge: false
---

# Teams, Zulip and Web Push notifications skip the outbound address policy

## Problem
Found by the security scan of 2026-12-31 (findings M1 and L3, reported by earlier scans, checked again in the code today).

**Severity: Medium** on an installation shared by several organizations, Low on a private one. **Who can trigger it:** an organization admin (Teams, Zulip); any signed-in user for their own Web Push contact.

SolidPing has one policy for the addresses it may connect to on behalf of a user (`EgressGuard`), which refuses private, loopback and cloud metadata addresses when the operator asks for it. Three senders do not apply it:

- `server/internal/notifications/msteams.go:78` uses `httpclientpool.NewClient` and never calls `ValidateSenderURL`.
- `server/internal/notifications/zulip.go:98` does the same, with the bot's credentials in the request.
- `server/internal/webpush/sender.go:92` leaves the library's default client, and the `endpoint` of the subscription is a free URL sent by the browser.

A user can therefore make the server send a POST to an address of its internal network. For Teams and Zulip a part of the response body comes back in the delivery error (`bodySnippet`), which the integration page shows through `lastDeliveryError` (`server/internal/handlers/integrations/chat_webhook_url.go:71`). For Web Push only the status is returned.

The other senders are right: `server/internal/notifications/ntfy.go:39` and `:72`, and `gotify.go`.

## Proposal
1. `msteams.go` and `zulip.go`: copy the ntfy pattern, that is `egressGuardFrom(jctx)`, then `ValidateSenderURL` on the configured URL before the request is built, then `httpclientpool.NewGuardedClient`. Zulip validates the final endpoint, not only the site setting. Its transport error also goes through `httpclientpool.RedactURLError`, like the others.
2. `webpush/sender.go`: add the guard to `webpush.Options`, refuse an endpoint that is not `https`, validate it, and pass a guarded client in the library's `HTTPClient` option with an explicit timeout.
3. Give the guard to every caller of `webpush.Send`:
   - `server/internal/notifications/webpush.go:72`
   - `server/internal/jobs/jobtypes/job_escalation_step.go:802`
   - `server/internal/handlers/usernotifications/service.go:890`
   - `server/internal/handlers/integrations/service.go:2740`
   - `server/internal/opsnotifywire/wire.go:287`

   Setting it once where `WebPushOptions` is built is better than five separate changes, if every caller reads it from there.
4. A refused address is a permanent error, not retried, with the message the other senders give.
5. Add a test that keeps this from coming back: no production file of `server/internal/notifications` or `server/internal/webpush` calls `httpclientpool.NewClient` or uses `http.DefaultClient`, except a list in the test, each entry with its reason (a fixed vendor address).

## Tests
- `server/internal/notifications/msteams_test.go` and `zulip_test.go`, the regressions, which fail before the fix: with a guard that refuses private addresses and a local test server, the send fails with the policy error and the server receives no request.
- `server/internal/webpush/sender_test.go`: the same, plus an `http` endpoint refused.
- A public name that resolves to a private address is refused at connection time, for each of the three.
- A redirect from an accepted address to a refused one is not followed.
- Positive control: with a guard that allows the test server's address, each of the three delivers, and the received body is the expected one.
- Positive control: without a policy (nil guard) nothing changes.

## To verify
- Which clients of `server/internal/notifications` still use `NewClient` for a fixed vendor address, for the list of step 5.
- That the existing tests using an `http` Web Push endpoint can run with a TLS test server.
