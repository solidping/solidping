---
model: sonnet
effort: high
---

# A Pelican administrator has to set SolidPing up by hand, outside the panel

GitHub Issue: https://github.com/fclairamb/solidping/issues/1734

Needs `2026-12-27-01-pterodactyl-automatic-checks.md` implemented first.

## Source

The issue asks for a SolidPing plugin for Pelican, listed on the plugin hub, next to the community plugin another monitoring tool has. Expected: a connection form, automatic sync, "Test connection", "Sync now", checks created when a server is installed and handled when it is deleted.

Checked against Pelican v1.0.1 (2026-12-24), its plugin docs and its terms on 2026-12-27. The issue is right on the technology, on the review of every version and on the disclosure rule. One thing changes its table: with spec 01, SolidPing itself creates, renames, pauses and resumes the checks. The plugin does not need to map eggs or upsert one check per server, and must not: two owners of the same checks would fight.

## Problem

After spec 01, the setup is still manual: create an administrator's API key, create the check in SolidPing, turn on `allServers` and discovery. Then a new server waits for the next listing (5 minutes at best), and a deleted one can alert until enough listings miss it. The panel knows both events at once.

## Why a spec

- A new component in another language, with its own tests.
- Product decisions the issue leaves open.
- It handles credentials of both systems.

## What this spec delivers, and what only the owner can do

| In this repository, by the implementer | Only the owner, not to be done by an agent |
|---|---|
| The plugin source in `integrations/pelican/solidping/`, its tests and its docs | Create a separate repository, if wanted later |
| A script that builds the installable zip | Create the hub account and accept its terms |
| The text of the hub page, in the plugin's `README.md` | Submit the plugin, answer the review, publish versions |

Do not contact pelican.dev beyond reading its docs, do not open anything on Pelican's repositories, and do not write anywhere that the plugin is on the hub: it is not.

## Proposal

### 1. The plugin

`integrations/pelican/solidping/`, not `plugins/`, which holds SolidPing's own check plugins (`plugins/gopher`). The folder name must equal the plugin id, `solidping`.

```
plugin.json                 id solidping, category plugin, panels ["admin"], panel_version ^1.0.1
LICENSE README.md           the license of this repository (AGPL-3.0)
config/solidping.php        reads SOLIDPING_* from the environment
lang/en/strings.php         every string of the plugin
src/SolidPingPlugin.php     Filament plugin + HasPluginSettings
src/Providers/              events and the HTTP client
src/Services/               the SolidPing API client, the connection
src/Jobs/                   the queued calls
src/Filament/Admin/Pages/   the status page with its buttons
```

No Composer dependency: Laravel's HTTP client is enough. No migration: keep the UID of the source check and the identifier of the API key with the settings.

**Settings** (`getSettingsForm`, saved with `EnvironmentWriterTrait`, prefix `SOLIDPING_`):

| Field | Default |
|---|---|
| SolidPing URL | The hosted service's address, as the docs give it. Editable for a self-hosted server |
| Organization (slug) | empty |
| Access token, of an organization admin | empty. Password field, never filled back: leaving it empty keeps the stored one |
| Follow servers automatically | on |
| Private location | empty. The region of the source check, for a panel SolidPing cannot reach |

**Admin page "SolidPing"**, visible only to a root administrator: the state of the connection, a link to the panel's check in SolidPing, and three buttons.

- **Test connection**: a read call. Tells apart: unreachable, token refused, unknown organization, token without the admin role.
- **Connect**:
  1. Reuse the key the plugin created, if it still exists in the panel. Otherwise create a Client API key for the current user with `User::createToken`, with the memo `SolidPing`, and log it as the panel's own controller does (`user:api-key.create`).
  2. `PUT /api/v1/orgs/{org}/checks/{slug}`, slug `pelican-panel` by default, type `pterodactyl`, with the panel's `APP_URL`, the key, `allServers: true` and `discovery: {period: "5m", autoCreate: "all"}` (`off` when automatic following is off).
  3. If that call fails, delete the key just created. If it succeeds with a new key, delete the previous one the plugin had created, never another.
  4. When the plugin's check already exists (by its stored UID), send `PATCH` with the config only. `PUT` on an existing check overwrites its name, description and labels, empty ones included (`UpsertCheck`, `server/internal/handlers/checks/service.go:2968`), which would erase what a person changed.
  5. If a check with this slug exists and the plugin did not create it, refuse and say so: never overwrite it.
- **Sync now**: `POST /checks/{uid}/discovery/run`.

Before **Connect**, the page says what will happen: a key with the rights of this administrator is created and stored in SolidPing, and SolidPing will call the panel.

**Events**, only when connected and following is on. Each one dispatches a queued job (short timeout, a few retries with a delay, errors reported and never thrown to the panel). An unreachable SolidPing never blocks nor fails an installation or a deletion.

- `App\Events\Server\Installed` with `successful`: run the discovery. Skip when one is already queued (unique job), so 50 installations make few calls.
- A server deleted (Eloquent `deleted`): find its checks with `GET /discovery/checks?group=uuid:<server uuid>&sourceCheckUid=<uid>&promoted=true` and disable them, so that no incident opens before the listings notice. Only rows of our source check. The job carries the UUID, not the model, which no longer exists. A pause made this way counts as a person's choice for discovery, which is right: the UUID never comes back.

A rename needs nothing: the next listing handles it.

**Security**: the token and the API key never appear in a log, an exception report, a notification or the page. Refuse a URL that is not `http(s)`. Do not follow redirects with the token.

**Uninstalling**: the README says what stays: the checks in SolidPing and the API key in the panel, with how to remove both.

### 2. Disclosure

Pelican's terms forbid undisclosed calls to remote services and hidden telemetry. The README (used for the hub page) starts with a section "Remote services": the plugin calls only the SolidPing server set in its settings, when, and what it sends (panel URL, an API key, server UUIDs), and SolidPing then calls the panel's Client API. The plugin has no telemetry. Say that the server names, nodes and addresses are read by SolidPing.

### 3. Build and CI

- `integrations/pelican/build.sh` makes `solidping-<version>.zip` holding the `solidping/` folder, without tests nor the `meta` key of `plugin.json`. Publishing it is the owner's.
- A path-filtered workflow `.github/workflows/pelican-plugin.yml` on `integrations/pelican/**`: PHP syntax, Pint, and the tests, against a pinned Pelican tag. Actions pinned to exact release tags, as elsewhere here.
- The plugin is not embedded in the SolidPing binary nor in its Docker image.

### 4. Docs

A page `web/docs/docs/features/pelican.md` (and French): what the plugin does, installation from the folder (copy to `plugins/`, `php artisan p:plugin:install solidping`), the need for a queue worker, the settings, the private network case, what stays after uninstalling. Link it from `check-types.md#pterodactyl`. No comparison with another product.

## Tests

PHP, in the plugin's folder, run inside a checkout of the pinned panel, with `Http::fake`:

- Connect: creates one key and sends the expected body; a second Connect creates no other key; a failed call leaves no key; an existing foreign check is refused; a key deleted in the panel is replaced.
- Test connection: each error has its own message.
- `Installed` successful queues a run; failed does not; nothing is queued when following is off or the plugin is not connected.
- Deleting a server disables only the checks of its group and source. SolidPing unreachable: the deletion succeeds and the job retries.
- The token is absent from the settings form data, the logs and the notifications. A user who is not a root administrator cannot open the page.

End to end, by hand and reported in the PR: a real Pelican panel in Docker and a local SolidPing. Install the plugin from the zip, connect, check that a server appears as a check, delete it, check that its check is paused. Without Wings, create the server rows with the panel's factories or a seed. Screenshots of the settings and of the page.

**If the plugin cannot be run in a real panel, do not ship it on the strength of the fakes alone**: say so in the report and leave this spec in `specs/todos/`.

## Out of scope

- One API call per server from the plugin, the mapping of eggs, pushing the state to `heartbeat` checks.
- Pages for the users of the panel, a status page inside the panel.
- Pterodactyl: this plugin system is Pelican's. Spec 01 works with both.

## To verify

- `NewAccessToken::plainTextToken` in the panel gives the full key. Pelican's account keys start with `pacc_` (`app/Models/ApiKey.php:217` in the panel), not `ptlc_`. `checkpterodactyl` has no rule on the prefix, so it should be accepted.
- What `PATCH` does with a config that leaves out the stored secret (kept or erased).
- The slug limits (the OpenAPI file says 3 to 40 characters).
- That `PATCH` with `enabled: false` is how a check is paused.
- Where a plugin's admin page and the settings of an installed plugin appear in Pelican 1.0.1.

## Resolved open questions

Each decision below is a directive for the implementer.

1. **This repository or its own?** **Decision** (autopilot: recommended answer): this one for now, in `integrations/pelican/`. It can be reviewed and tested with the API it calls, and moved later with its history. Trade-off: PHP in a Go and TypeScript repository, hence the path-filtered workflow.
2. **Who creates the checks: the plugin or SolidPing's discovery?** **Decision** (autopilot: recommended answer): discovery. One owner, the same result for Pterodactyl, and a missed event is caught up by the next listing. Trade-off: SolidPing must reach the panel, directly or from a private location.
3. **What does deleting a server do?** **Decision** (autopilot: recommended answer): pause its checks, as spec 01 does. Trade-off: the administrator deletes them in SolidPing.
4. **Which license?** **Decision** (autopilot: recommended answer): AGPL-3.0, the one of this repository. Pelican's docs suggest MIT or GPL v3 but leave the choice to the author.

## Left to the owner

To repeat in the PR description, as not done:

1. Review the plugin, and decide on a separate repository.
2. Create the hub account, read and accept <https://pelican.dev/tos>. The public pages do not describe the submission form nor a rule on AI-assisted code: ask Pelican before submitting. Their own plugin repository refuses pull requests that are mostly AI-generated.
3. Submit the zip with the README's text, and set `url` and `update_url` in `plugin.json` to what the hub gives.
4. Once listed, say so in the docs and on the website.

## Closing the issue

This spec and `2026-12-27-01-pterodactyl-automatic-checks.md` close #1734 together. The implementing PR body **must** carry `Closes #1734`. When both are archived to `specs/done/`, verify the issue is closed and, if not:

    gh issue close 1734 --comment "Implemented by <PR or commit>; specs: <archived paths>"

The listing on the hub stays with the owner and does not keep the issue open.
