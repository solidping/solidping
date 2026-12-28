# SolidPing for Pelican

## Remote services

The plugin calls one remote service only: **the SolidPing server set in its
settings** (by default the hosted service, `https://solidping.io`). It has no
telemetry and calls nothing else.

| When | What is sent |
|---|---|
| **Test connection** | The access token, to read the organization |
| **Connect** | The access token, the address of this panel (`APP_URL`) and a key of the panel's Client API, which SolidPing stores |
| **Sync now**, and when a server finishes installing | The access token, to ask for a new listing |
| When a server is deleted | The access token and the UUID of the server, to pause its checks |

**SolidPing then calls the Client API of this panel** with that key, every few
minutes. It reads the list of the servers with their names, nodes, addresses,
eggs and state. The key has the rights of the administrator who pressed
Connect: use a dedicated administrator for it, and restrict the key to the
address of your SolidPing server if it has a fixed one.

## What it does

Monitor the servers of your [Pelican](https://pelican.dev) panel with
[SolidPing](https://solidping.io), hosted or self-hosted. Connect the panel once:
SolidPing then creates a check for each server, renames it with the server, and
pauses it when the server is deleted.

## Requirements

- Pelican 1.0.1 or later (1.x).
- A queue worker (the panel's Docker image runs one). The calls made when a
  server is installed or deleted are queued.
- A SolidPing organization and an access token of one of its admins.
- SolidPing must be able to reach the panel, directly or from a private
  location (see below).
- A writable `.env` file: the settings are saved there. A `SOLIDPING_*`
  variable set in the environment of the server wins over the settings.

## Installation

Copy the `solidping` folder to the panel's `plugins/` directory, then:

```bash
php artisan p:plugin:install solidping
```

Or import `solidping-<version>.zip` under **Admin > Plugins**.

## Setup

1. In SolidPing, create an access token with an admin account of your
   organization.
2. In the panel, under **Admin > Plugins**, open the settings of SolidPing.
3. Open **Admin > SolidPing**, press **Test connection**, then **Connect**.

| Setting | Default |
|---|---|
| SolidPing URL | `https://solidping.io`. Change it for your own server |
| Organization (slug) | empty |
| Access token | empty. Never shown again: leave it empty to keep the stored one |
| Follow servers automatically | on |
| Private location | empty |

**Connect** creates a key of the Client API (memo `SolidPing`) for you, and a
check of type `pterodactyl` named `Pelican panel` (slug `pelican-panel`) with
`allServers` and automatic check creation. Pressing it again updates that check
and uses the same key. A check with this slug that the plugin did not create is
never overwritten.

After changing the URL, the organization, the private location or the automatic
following, press **Connect** again.

## A panel on a private network

If SolidPing cannot reach the panel, run a
[private location](https://docs.solidping.io/features/private-locations) near it
and set its name in **Private location** (`@office`). An agent of the location
must be running before you press **Connect**.

**Limit:** the secrets of a check that only runs on a private location are
sealed for its agents, so SolidPing cannot copy the panel's key to the server
checks. The servers are then **suggested** in SolidPing, for you to promote,
instead of being created automatically. Deleted servers still pause the checks
you promoted.

## Uninstalling

Uninstalling the plugin leaves two things:

- **The checks in SolidPing.** Delete or pause the `Pelican panel` check and the
  checks of your servers there (they carry the label `discovery-source`).
- **The API key in the panel.** Delete the key with the memo `SolidPing` under
  your profile, **API Keys**.

The `SOLIDPING_*` lines of the `.env` file also remain: remove them.

## License

AGPL-3.0, see [LICENSE](LICENSE).
