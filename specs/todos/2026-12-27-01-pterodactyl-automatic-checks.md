---
model: opus
effort: high
---

# A game server created on a Pterodactyl or Pelican panel is only suggested: nobody monitors it until an admin promotes it

GitHub Issue: https://github.com/fclairamb/solidping/issues/1734

This is the server half of the issue, and the "smaller first version" it asks about. The panel plugin is the second half: `2026-12-27-02-pelican-panel-plugin.md`, which needs this one first.

## Source

The issue asks for a Pelican plugin that keeps the checks in step with the panel's servers: created on install, renamed, removed with the server. It lists what SolidPing lacks, and asks whether a first version could be automatic creation for `pterodactyl` discovery, "as `docker` already has (`autoCreate`)", with the plugin doing only the initial setup.

Where the issue is right: discovery only suggests for this type, and the `docker` mechanism fits. What it misses is in the next section: two gaps would make a plain "turn `autoCreate` on" useless or harmful on a real panel.

## Problem

1. **`autoCreate` is refused.** Only `docker` has `SupportsAutoCreate` (`checkers/checkerdef/types.go:581`), so `ValidateDiscoveryConfig` (`checkerdef/discovery.go:383`) rejects it on `pterodactyl`. The suggester (`discovery/pterodactyl.go`) sets no `AutoCreate` on its rows, and `Discover` (`checkpterodactyl/discover.go`) does not set `IncludesStopped`, so nothing would be created or paused either.
2. **An administrator's key does not list the servers of the panel.** `listServers` (`checkpterodactyl/client.go:272`) calls `GET /api/client` without `type`. Both panels then return only the servers the key's owner owns or is a subuser of. All of them come with `type=admin-all`. On a panel where customers own their servers, discovery finds almost nothing today. `GET /servers/{id}` and `/resources` do accept an administrator's key for a server it does not own.
   `admin-all` with a key that is not an administrator's answers **200 with an empty list**, not an error. Read as a listing, that means "every server was removed".
3. **A new API key does not reach the promoted checks.** `InheritSourceSecrets` (`handlers/checks/source_secrets.go:27`) copies the panel's key once, at promotion. With checks created automatically, renewing the key means editing every server check by hand, and all of them go down in the meantime.
4. **The words say "container".** The version reasons (`discovery/autocreate.go:37`), the dashboard strings (`locales/en/discovery.json`, `form.autoCreateOptions`, `allNote`, `hintDockerAuto`, `agent_outdated`) and the address field are about Docker.

What already works and is reused as is: the rename (`Owned: name`), the dependency on the panel check, the copy of the key at creation, the slug conflict, the quota, the interrupted promotion, pause and resume (`Sink.FollowPresence`), and the labels `auto-discovery` and `discovery-source=<panel check uid>`, which a dynamic status page section can select.

## Why a spec

- A new config key and a new value accepted by the API.
- Product decisions the issue leaves open.
- More than 4 source files, and secrets copied from one check to others.

## Proposal

### 1. Accept the setting

- `SupportsAutoCreate: true` for `pterodactyl` in `checkerdef/types.go`.
- `labeled` and `address` make no sense here (a panel server has no `solidping.*` label, its allocation gives the address). Add `CheckTypeMeta.AutoCreateFromLabels` (JSON `autoCreateFromLabels`), true for `docker` only. Without it, `ValidateDiscoveryConfig` refuses `autoCreate: "labeled"` and `discovery.address`, with a message that says which value is accepted.
- `ValidateDiscoveryConfig` also refuses `autoCreate` other than `off` when the config has a `server`: that check watches one server, not the panel. Existing configs with `discovery` and `server` keep saving.
- The rules on one region, on `manual` and on the admin role apply unchanged.
- Expose the new flag in `GET` check types (`handlers/checktypes/service.go`) and `openapi.yaml`. Regenerate `schemas/pterodactyl.json` with the repository's generator.

### 2. List every server of the panel

New boolean `allServers` in the check config, off by default, so an existing check does not start suggesting other people's servers.

- `listServers` sends `type=admin-all` when it is on. The panel check uses the same scope for its `servers_total`.
- **An empty answer is never trusted blindly.** With `allServers` on and a total of 0, read `GET /api/client/account`. If the account is not an administrator (`admin`), return a new error `ErrNotAdministrator` ("the API key is not an administrator's: it cannot list all the servers of the panel"). The panel check is then down, the listing fails, and a failed listing counts no miss, so nothing is paused. An administrator with 0 servers is a normal empty panel.
- Do not require `admin` when the list is not empty: Pelican has administrator roles that are not root and still get a list.
- `allServers` with `server` set is refused, on the field `allServers`.

### 3. Create the checks

In `checkpterodactyl/discover.go`, set `IncludesStopped: true` on every page: the Client API lists a server whatever its state. An older agent does not send it: checks are created, never paused, and the source says the agent must be upgraded, as for Docker.

In `discovery/pterodactyl.go`, set `AutoCreate`:

| Row | Created automatically when |
|---|---|
| Server check | The panel reports the server ready. Not while `installing`, `install_failed`, `reinstall_failed`, `restoring_backup` or suspended: the row stays a suggestion and is created by the listing that sees it ready |
| Game check (`minecraft`, `a2s`) | Same condition, and the address can be expected to answer: the allocation's alias, a public IP, or the node's host name. With a private, loopback or link-local IP it stays a suggestion |

- **Create at the first listing.** The rule "listed twice" protects from one-off containers (`AutoCreatable`, `discovery/autocreate.go`). A server that finished installing is not one. Emit `AutoCreateLabeled`, which `AutoCreatable` creates at once in any mode, and comment why there: a ready server is taken as asking for its check.
- Once created, a check is not affected by these conditions: a server suspended later keeps its check, which goes down.
- To keep a server out, delete its check or dismiss its suggestion. Discovery already remembers it.
- Replace the reasons in `discovery/autocreate.go` with neutral ones: `discovery: removed from its source` and `discovery: listed again by its source`.

### 4. Give a new key to the checks discovery created

When a source check is updated and a secret field of its type changed, copy the new value to its checks, only if all of this is true:

- the check was created automatically (`disc.CreatedAutomatically`), is not deleted, and is not under config-as-code (`solidping-managed`);
- it has the same type and the same target fields as the source (`sameTarget`), both before and after the update: a key is never sent to another address;
- its stored secret equals the source's **previous** one. Another value was set by a person and stays.

Do it in `handlers/checks`, next to `InheritSourceSecrets`, after the source is saved, as a system change with the reason `discovery: secret changed on its source`. A failure on one check is logged without the config and does not fail the save of the source. A key sealed in the browser cannot be read: skip. Never log or return a secret.

This also applies to `docker` checks if that type has secret fields; it is a generic rule, not a case on the type.

### 5. Dashboard

- `components/checks/form/types/game.tsx`: a switch **All the servers of the panel** (`allServers`), shown without a server identifier, with the hint "Needs the API key of an administrator. Without it, only the servers that user owns or shares are listed." `data-testid="pterodactyl-all-servers"`.
- `components/checks/form/discovery-section.tsx`: without `autoCreateFromLabels`, offer `off` and `all` only, hide the address, and use texts about servers: "For all servers", "A check is created for each server the key can see. Delete a check to leave its server out.", and a hint that says a check is paused when its server is deleted.
- `agent_outdated`: a neutral text ("it does not see stopped containers" is wrong here).
- `lib/discovery-from-checks.ts` must not send `labeled` or `address` for a type that refuses them.
- Strings in every locale.

### 6. Docs

`web/docs/docs/features/discovery.md` (settings table, "Create checks automatically", with a part for game panels) and `check-types.md#pterodactyl` (`allServers`, the key's scope, automatic checks, the new key), plus the French pages. State the version as the repository's rule asks. Include:

- the complete config: `{"url": "https://panel.acme.com", "apiKey": "ptlc_...", "allServers": true, "discovery": {"period": "5m", "autoCreate": "all"}}`;
- Pelican's account keys start with `pacc_`, where the docs only mention Pterodactyl's `ptlc_`;
- a stopped server is down and opens an incident. For a planned stop, use a maintenance window or pause the check;
- a deleted server: its check can go down until `goneAfter` listings in a row miss it, then it is paused with its history;
- an administrator's key gives wide access to the panel: use a dedicated user and restrict the key to SolidPing's IP in the panel;
- how to show all the servers on a status page: a dynamic section on the label `discovery-source`;
- a panel on a private network: run the check from a private location, with a key stored by the server.

## Tests

Go, table-driven, against an `httptest` panel (as in `checkpterodactyl/checker_test.go`):

- `checkerdef/discovery_test.go`: `all` accepted on `pterodactyl`; `labeled`, `address`, and `all` with a `server` refused. `docker` still accepts all of them.
- `checkpterodactyl`: `allServers` sends `type=admin-all` on the listing and the count, and nothing without it. Empty list with a non-administrator account: error. Empty list with an administrator: success. A non-empty list with `admin: false`: success. Every page has `IncludesStopped`.
- `suggest_pterodactyl_test.go`: `AutoCreate` for ready, each non-ready status and suspended; the game check for an alias, a public IP, a wildcard IP with a node host name, `192.168.x.x`, `127.0.0.1`, `fd00::1`.
- `handlers/discovery/autocreate_test.go`: a ready server gets its check at the first listing, with the panel's key, the dependency and the labels. An installing one gets it at the listing that sees it ready. Turning `all` on with an unchanged listing creates the checks. Removed: paused after `goneAfter`; back: resumed. A listing that fails with `ErrNotAdministrator` pauses nothing (regression for the mass pause).
- Key: a changed key reaches the automatic checks; not one with another key, one promoted by hand, a managed one, one on another URL, nor any when the source's URL changes in the same save.
- Vitest `discovery-section.test.tsx`: options and texts for both kinds of types. Extend `e2e/discovery-from-checks.spec.ts`: set `allServers` and "For all servers", save, reload, at desktop and phone widths.

## Out of scope

- A setting that makes `offline` not down.
- Game checks for more games. The query port is unknown for them; the server check covers them.
- Following a panel that moves to another URL.
- Opting a server out from the panel (a tag or a word in its description).

## To verify

- The generator command of `server/internal/checkers/schemas/*.json`, and the test that fails when they are stale.
- Where `UpdateCheck` (`handlers/checks/service.go:2469`) still has the previous decrypted config, and that `UpsertCheck` (`:2968`) goes through the same path.
- That a listing failure of a `Discover` error leaves `missed_listings` alone (`listingtask/server.go`).

## Resolved open questions

Each decision below is a directive for the implementer.

1. **What happens to the check of a deleted server?** **Decision** (autopilot: recommended answer): pause it, as for a removed container. SolidPing never deletes a check by itself, and the history stays. Trade-off: paused checks pile up on a panel with a lot of turnover; they can be listed with `goneFromSource=true` and deleted.
2. **Does stopping a server on purpose open an incident?** **Decision** (autopilot: recommended answer): yes, as today. The panel does not say whether a stop was wanted, and a missed outage is worse. Trade-off: noise for servers stopped every night; a maintenance window covers them.
3. **Create the game check too, or only the server check?** **Decision** (autopilot: recommended answer): both, with the address rule of section 3. The server can run while the game does not answer. Trade-off: a stopped server opens two incidents.
4. **How is the scope of the key chosen?** **Decision** (autopilot: recommended answer): the explicit `allServers`. Detecting an administrator's key would change what existing checks list.

## Closing the issue

This spec and `2026-12-27-02-pelican-panel-plugin.md` close #1734 together. The implementing PR body **must** carry `Closes #1734`. When both are archived to `specs/done/`, verify the issue is closed and, if not:

    gh issue close 1734 --comment "Implemented by <PR or commit>; specs: <archived paths>"
