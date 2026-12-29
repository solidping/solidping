---
sidebar_position: 11.5
title: Android agent app
---

# Android agent app

**SolidPing Agent** is an Android app that turns a phone into a
[private location](./private-locations.md). The phone runs the checks you assign to that
location, from the network it is connected to, and reports the results to your SolidPing server.

It runs the same agent as the [container](./private-locations.md#3-run-the-agent)
(`SP_NODE_ROLE=agent`), built for Android, so everything the private-locations page says about
enrollment, sealed credentials and the security model applies unchanged. It works with the hosted
service and with a self-hosted server.

## Why a phone

- **Reach what the internet can't**: on a home lab Wi-Fi, an office LAN or a VPN, the phone
  checks services that only exist there (a NAS, a printer, an intranet, a router admin page).
- **See what a real connection sees**: on mobile data or a residential line, checks measure the
  latency and failures your users get, not what a datacenter sees.
- **Reuse a spare phone**: an old phone on a charger is a silent, always-on probe with its own
  battery backup.

## Install

- **Google Play**: the app is in a closed test before its public release. Join the
  [tester group](https://groups.google.com/g/solidping-android-testers), then opt in at
  [play.google.com/apps/testing/io.solidping.agent](https://play.google.com/apps/testing/io.solidping.agent).
- **APK**: every release attaches a signed APK to the
  [GitHub releases](https://github.com/solidping/android-agent/releases) of
  `solidping/android-agent`.

It needs Android 7.0 (API 24) or later, on an arm64 or x86_64 device. No root is needed, ICMP
checks included.

## Set it up

1. In the dashboard, open **Organization → Private locations**, add a location (or pick one) and
   mint an **enrollment token** (`spe_…`). The token is shown once, enrolls one agent and expires
   after 24 hours.
2. In the app, check the server URL (it defaults to the hosted service, `https://solidping.io`), paste the
   token and tap **Start agent**.
3. Allow notifications, and turn off battery optimisation for the app when it asks. Keep the phone
   plugged in.
4. [Target the location from a check](./private-locations.md#4-target-the-location-from-a-check).

The agent runs as a foreground service with a permanent notification. It starts again after a
reboot if it was running, and reconnects by itself when the network comes back.

On the hosted service each plan includes a number of private-location agents (one on the free
plan). A self-hosted server has no limit.

## Choose the networks its checks may reach {#allowed-networks}

A new agent reaches the internet only. To check a device on the phone's own network, open
**⋮ → Settings → Networks the checks may reach** in the app:

- **Everything**: every address, the phone itself included.
- **Internet**: every public address.
- **All private networks**: any home, office or VPN network.
- **Only some networks or devices**: tap **Add this Wi-Fi network**, or type an address
  (`192.168.1.5`) or a network (`192.168.1.0/24`).

Tap **Save**: a running agent restarts with the new choice. Only the phone decides, the server
cannot change it.

This is the [`SP_AGENT_ALLOWED_NETWORKS`](./private-locations.md#local-networks) setting of the
agent, whose value is shown at the bottom of the screen. Give the same choice to every agent of a
location. A phone enrolled before SolidPing v0.79 reaches everything until you choose, and will
need a choice to reach local networks starting July 1, 2027.

## Updates

The app embeds one SolidPing version, and the agent's self-update is off: a new SolidPing version
ships as a new app version. Update the app when the dashboard marks the agent as
[outdated](./private-locations.md#the-outdated-badge).

## Identity and removal

The agent's keys (`agent-keys.json`) stay in the app's private storage, are excluded from
backups and are never logged. **Reset identity** in the app deletes them. To retire a phone,
reset its identity or uninstall the app, then delete the agent in the dashboard. To enroll it
again, mint a new token.

The app only talks to the server you enter: no ads, no analytics, no third-party SDK. See the
[privacy policy](https://www.solidping.io/legal/android-agent).

## Source

The app is open source: [solidping/android-agent](https://github.com/solidping/android-agent).
