---
sidebar_position: 46
title: Pelican plugin
---

# Pelican plugin

*Since v0.79.* A plugin for the [Pelican](https://pelican.dev) panel connects it
to SolidPing from the panel itself: one button creates the
[panel check](./check-types.md#pterodactyl), SolidPing then creates a check for
each server, and pauses it when the server is deleted. It works with the hosted
service and with a self-hosted server.

The plugin needs Pelican 1.0.1 or later (1.x). It is not part of the SolidPing
binary or Docker image: it lives in
[`integrations/pelican/`](https://github.com/fclairamb/solidping/tree/main/integrations/pelican)
of the repository.

## What it does

| In the panel | In SolidPing |
|---|---|
| **Connect** | Creates a `pterodactyl` check of the panel with `allServers` and [automatic creation](./discovery.md), with a key of the Client API |
| A server finishes installing | Lists the panel at once, instead of at the next listing |
| A server is deleted | Disables the checks of that server, before the listings notice |
| **Sync now** | Lists the panel now |

SolidPing alone creates, renames, pauses and resumes the checks. The plugin only
calls SolidPing, and has no telemetry. The panel address, a key of its Client API
and the UUID of deleted servers are what it sends. SolidPing then reads the
server names, nodes and addresses through the panel's Client API.

The key has the rights of the administrator who presses **Connect**: use a
dedicated administrator for it.

## Installation

Build the zip with `integrations/pelican/build.sh` (needs `jq` and `zip`) and
import it under **Admin > Plugins**, or copy the folder
`integrations/pelican/solidping` to the panel's `plugins/` directory, then:

```bash
php artisan p:plugin:install solidping
```

A **queue worker** must run (the panel's Docker image has one): the calls made
when a server is installed or deleted are queued. An unreachable SolidPing never
blocks an installation or a deletion.

## Settings

Under **Admin > Plugins**, open the settings of SolidPing. They are saved in the
panel's `.env` file.

| Setting | Default | Description |
|---|---|---|
| SolidPing URL | `https://solidping.io` | Your server if you host it yourself |
| Organization (slug) | empty | |
| Access token | empty | A token of an organization **admin**. Never shown again: leave it empty to keep it |
| Follow servers automatically | on | Off: no call on install or delete, and SolidPing suggests servers instead of creating checks |
| Private location | empty | See below |

Then open **Admin > SolidPing** (root administrators only), press **Test
connection**, then **Connect**. Pressing **Connect** again updates the same
check with the same key. Press it again after changing a setting.

## A panel on a private network

If SolidPing cannot reach the panel, run a
[private location](./private-locations.md) near it and set it in **Private
location** (`@office`), with an agent of it running.

**Limit:** the secrets of a check that only runs on a private location are sealed
for its agents, so SolidPing cannot copy the panel's key to the server checks.
The servers are then **suggested**, for you to promote, instead of being created
automatically.

## Uninstalling

Uninstalling the plugin leaves:

- the checks in SolidPing: delete or pause the `Pelican panel` check and the
  server checks (label `discovery-source`);
- the API key in the panel: delete the key with the memo `SolidPing` in your
  profile;
- the `SOLIDPING_*` lines of the panel's `.env` file.
