---
model: opus
effort: medium
pr: own
automerge: false
---

# The single sign-on link can be confirmed from a browser that did not sign in at the provider

## Problem

Found by the security scan of 2027-01-01 (finding N2).

**Severity: Low.** It needs the victim's click on a page that names their own account, and the provider must state the victim's address.

A member whose address is outside the domains of an organization confirms, once, the link between their account and a person of the organization's identity provider. The code relies on this: "only the browser that signed in at the provider can confirm, so nobody gets somebody else to link the wrong person" (`server/internal/handlers/sso/outside.go:31`, also `wiki/features/sso-connections.md:91`). That is not enforced:

- `begin` and `finishFlow` (`server/internal/handlers/sso/flow.go:69`, `:86`) keep the state of the sign-in in the database only. Nothing ties it to a browser.
- `Callback` (`connection_handler.go:243`) then sets the `sp_sso_link` cookie in whatever browser opens the callback address (`askToConfirm`, `outside.go:299`).

So somebody can sign in at the provider, keep the callback address without opening it, and have the member open it. The member sees a page that asks to confirm their own address. If they do, the other person's identity is linked to their account.

**Who can trigger it:** a person who can sign in at the organization's provider with the member's address on their profile (an administrator of the provider, or anyone where the provider lets people edit their address).

**Impact:** that person then signs in as the member, in that organization only. The member can be its owner, when the owner's address is outside the domains.

The existing test helper `asked` (`server/internal/app/sso_contractor_api_test.go:58`) already shows it: it opens the callback with another HTTP client and receives the cookie.

PR #1970 lists the unbound state as a known limit for the sign-in. This spec is about the confirmation, which relies on a property that does not hold.

## Proposal

1. `Login` (`connection_handler.go:188`) creates a binding with `oauthstate.NewBinding`, stores its hash in `flow`, and sets the cookie with `oauthstate.SetBindingCookie` on the path of the callback. The Slack and Discord installs do the same (`integrations/slack/service.go:455`, `:590`).
2. `Callback` compares the cookie with `oauthstate.BindingMatches` and clears it. A mismatch answers like an unknown state (`OAuthCodeInvalidState`), before the code is exchanged. This covers every sign-in through a connection, not only the ones that end in a link, which also closes the login request forgery there.
3. The test of a connection (`flow.go:228`, `StartTest`) gets the same binding: the owner opens it from the dashboard.
4. `ServerCallback` (`connection_handler.go:225`) serves the connection of the whole instance: same check.
5. Two sign-ins at once in one browser must both work: name the cookie after the state, or keep a few values. Say which in a comment.
6. Correct the comment of `linkCookie` and the wiki page so they describe what enforces it.

## Tests

- `server/internal/app/sso_contractor_api_test.go`:
  - the callback of a sign-in started in one browser and opened in another: refused, no `sp_sso_link` cookie, and nothing pending on `GET /api/v1/auth/sso/link`. Fails before the fix.
  - positive control: the same callback in the browser that started it leads to the confirmation page, and confirming links the person.
- The same pair for a member inside the domains: another browser gets no session, the same one does.
- Two sign-ins started in the same browser both finish.
- `asked` and the other helpers keep one cookie jar from the start to the callback.

## To verify

- The sign-in started by a mobile app opens the login route and the callback in the same browser.
- The login route and the callback are on the same host. When the dashboard is opened on another host than `server.base_url`, the cookie would not come back: then redirect to the base URL first, or the sign-in breaks.
- A provider that answers with a form `POST` would not send a `SameSite=Lax` cookie. The connections only use the `query` response.
