# Threat model

Read by Anthropic's OSS Scanner before a scan (https://github.com/anthropics/oss-scanner).

## What SolidPing does

An uptime monitoring server: it runs checks (HTTP, TCP, DNS, databases, browser, JavaScript...) on a
schedule, opens incidents, sends notifications and publishes status pages. One Go binary (`server/`)
serves the REST API, the dashboard (`web/dash0`), the public status pages (`web/status0`), the jobs and
the check workers. The same code runs in two ways:

- **SaaS** (`SP_DEPLOYMENT_MODE=saas`): many organizations that do not trust each other share the same
  server, database and workers. **This is the demanding case: rate findings for it first.**
- **Self-hosted** (the default): usually one organization, whose admin also runs the server.

## Attackers, from the least to the most trusted

1. **Anonymous visitor**: public status pages (including password-protected ones), badges, subscriptions,
   sign-in and SSO callbacks, OAuth, heartbeat and webhook receivers, inbound email.
2. **The target of a check**: every byte it answers is hostile (protocol parsers, redirects, DNS answers,
   pages loaded in Chrome), and so is what is then shown in the dashboard or in a notification.
3. **Member of another organization**: must read and change nothing outside their own organization.
4. **Member of the organization**: roles are `owner > admin > user > viewer`. The current role counts,
   not the one in the token. API tokens and the MCP server give no more than the role of their owner.
5. **Private-location agent** (`SP_NODE_ROLE=agent`): enrolled by an organization, runs only its checks.
6. **Super admin and the operator** (environment, configuration, database, plugins directory): trusted.

## What must hold

- **Organization isolation**: every query of a resource is bound to the organization, also when the
  request holds a valid UID of another organization.
- **Egress policy** (`internal/egress`, `web/docs/docs/configuration/egress-policy.md`): under an
  enforcing policy, a check, script, browser page or notification never reaches a non-public address
  (redirects, DNS rebinding, driver-specific dialers, IPv6 forms of IPv4 addresses included).
- **A check author does not take over the worker**: no code execution, file read, environment read or
  use of the worker's own identity (cloud metadata, Kubernetes token, local sockets). JavaScript checks
  run in an in-process interpreter (goja) that must not be escaped.
- **Secrets**: credentials of checks and integrations are encrypted at rest when a master key is set,
  masked in API answers, and never in logs, results, exports or analytics. Secrets sealed in the browser
  for a private location are never readable by the server.
- **Accounts**: no takeover through SSO, invitations, email change, password reset, 2FA or OAuth.
- **Agents**: an agent gets only the jobs and secrets of its own regions and cannot act as another one.

## Where to look

Matters most: `server/internal/handlers`, `middleware`, `httpx`, `oauth`, `mcp`, `egress`, `checkers`,
`checkworker`, `relay`, `sealing`, `crypto`, `credmigrate`, `integrations`, `notifications`, `jmap`,
`db` (all under `server/internal/`), then rendering of untrusted text in `web/dash0` and `web/status0`.

Matters less, still in scope: the `sp` command line client, `deploy/`, `server/third_party/grdp`.

Out of scope: tests and test data, the development tools of `server/cmd/` (all but `sp`), `web/docs`, `examples/`, `specs/`,
`wiki/`, and the third-party services SolidPing talks to.

## How to exercise it

No network is needed. The checkout is `/src`, the Go module cache and the `node_modules` are in the image.

- Start a server (SQLite, test data, http://localhost:4000):
  `SP_RUNMODE=test SP_DB_TYPE=sqlite SP_DB_DIR=$(mktemp -d) solidping serve`
  Sign in with `POST /api/v1/auth/login` and `{"org":"test","email":"test@test.com","password":"test"}`.
  Add `SP_DEPLOYMENT_MODE=saas` for the SaaS defaults, enforcing egress policy included.
- Rebuild after a change: `cd /src/server && go build -o /usr/local/bin/solidping .`
- Tests on SQLite: `cd /src/server && go test -short ./internal/egress/...`
- Tests on PostgreSQL need the `tester` user, PostgreSQL refuses to run as root:
  `su tester -c 'cd /src/server && PATH=/usr/local/go/bin:$PATH GOMODCACHE=/go/pkg/mod SP_TEST_REQUIRE_POSTGRES=1 go test ./internal/oauth/'`
- API: `server/internal/app/openapi/openapi.yaml`. Routes and their middleware: `server/internal/app/server.go`.

Test mode has fixed credentials and test-only routes (`/api/v1/test/...`): these are not findings.

## How we rate severity

For the SaaS mode, unless the finding only exists when self-hosted.

- **Critical**: without an account, or with a free one: code execution on the server or a shared worker,
  reading or changing the data of other organizations at will, takeover of any account.
- **High**: takeover of an account that needs some condition; reading another organization's secrets or
  data; reaching private addresses or the worker's identity through a check with the answer readable;
  stored XSS that an anonymous visitor or a check target can plant in the dashboard; `viewer` or `user`
  becoming `admin`.
- **Medium**: a role doing one thing above its rights inside its own organization; blind SSRF; XSS that
  needs a member of the same organization; denial of service of the whole server by one request or one
  cheap account.
- **Low**: leaks of non-secret metadata, missing hardening with a concrete way to exploit it.

## Not vulnerabilities

- A self-hosted server that reaches private addresses: monitoring the internal network is its purpose,
  and the egress policy allows it there by default.
- What the operator or a super admin can do, exec plugins from `SP_PLUGINS_DIR` included.
- Plaintext secrets in the database when no master key is set (the server warns about it).
- Slowness caused by the volume of checks or requests a plan allows; missing headers or rate limits
  without an attack that works.
- A vulnerable dependency whose vulnerable code SolidPing does not reach.
