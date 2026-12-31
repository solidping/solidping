---
model: opus
effort: high
pr: own
automerge: false
---

# A forged header gets around the attempt limits of status page unlock and password reset

## Problem
Found by the security scan of 2026-12-31 (finding M10, reported by an earlier scan, checked again in the code today).

**Severity: Medium.** **Who can trigger it:** anyone who can reach the server, without an account.

Two limits count attempts per IP address, with an address the caller chooses:

- Unlocking a password-protected status page: `unlock` (`server/internal/handlers/statuspages/handler.go:1213`) gives `base.ExtractRemoteAddr(req)` to `Service.Unlock`, whose limiter (`server/internal/handlers/statuspages/password.go:177`, `:211`) allows a few attempts per address and page in 5 minutes.
- Requesting a password reset: `server/internal/handlers/auth/handler.go:847` gives the same value to `RequestPasswordReset` (`service.go:3419`, `bumpResetIPCounter`).

`ExtractRemoteAddr` (`server/internal/handlers/base/base.go:435`) trusts `X-Forwarded-For` from anyone, and its comment says it is not suitable for rate limiting. A different header value on each request gives a fresh budget: the page password can be guessed without a limit, each guess costing the server a deliberately slow hash, and the reset limit no longer holds back load.

Without any proxy header the function also returns `RemoteAddr` with its port, so each new connection is already a new address.

## Proposal
1. Use `base.ExtractTrustedClientIP` (`base.go:487`) with `Server.RateLimiting.TrustedProxies` in both places, as `server/internal/handlers/auth/device_handler.go:209` and `server/internal/handlers/statussubscribers/handler.go:81` do. Reuse the existing helper of the auth package rather than adding a third copy.
2. Behind a proxy that the operator did not declare (`SP_SERVER_RATE_LIMITING_TRUSTED_PROXIES` is 0 by default), every visitor now shares the proxy's address. So that a page read by many people does not lock itself:
   - the unlock limiter gives the attempt back when the password is right. Keep the check before the hash and take the slot there, so that parallel requests cannot pass the limit together;
   - log one warning, at most once per process, when a request with `X-Forwarded-For` reaches one of these limits while no trusted proxy is declared. It names the setting.
3. Correct the comment of `ExtractRemoteAddr` if needed, and leave its other uses (audit log, session list) alone: they only display the address.
4. Documentation: say in the rate limiting section of `web/docs/docs/configuration/` that these two limits depend on the setting too.

## Tests
- `server/internal/handlers/statuspages/password_test.go`, the regression, which fails before the fix: through the HTTP handler, wrong passwords from the same peer with a different `X-Forwarded-For` each time end in `429`.
- The same with a different source port each time and no header.
- The same for the password reset route, in `server/internal/handlers/auth/password_reset_edge_cases_test.go`.
- Right passwords do not use the budget: more successful unlocks than the limit, all accepted.
- Parallel wrong attempts never get more verifications than the limit.
- Positive control: with one trusted proxy declared, two different client addresses have separate budgets.
- Positive control: the right password still unlocks the page on the last attempt of the budget.

## To verify
- Other security decisions still using `ExtractRemoteAddr` (`grep -rn ExtractRemoteAddr server/internal`). Convert those that count or refuse something, and list the others in the PR.

## Resolved open questions
1. Behind an undeclared proxy, accept that wrong passwords typed by a few visitors can block the unlock form for everyone for 5 minutes, and log the warning that names the setting. Never trust a header that anyone can write. (autopilot: recommended answer)
