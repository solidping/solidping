---
model: opus
effort: high
---

# Private agents: the operator chooses which local networks checks may reach

> **Changed on 2026-12-28, before the first release.** The list is now everything the checks may reach, so an operator can also cut the internet. Two keywords join the networks: `public` (every public address) and `private` (RFC 1918, CGNAT and ULA, without loopback nor link-local). `public,192.168.1.0/24` is the internet and one network, `private` the local networks only, `192.168.1.0/24` that network and nothing else. `none` is gone: `public` replaces it wherever this spec says `none`, including the default of a new agent and `SP_EGRESS_ALLOW_PRIVATE=false`. The reported modes are `all`, `list` and `default-all`. A refused check is told the same thing for a public and a private address.

## Problem

A private-location agent can reach its whole LAN by default (`Config.EgressAllowsPrivateTargets`, `server/internal/config/config.go`, returns true for the agent role). Checks are created in the dashboard, so whoever controls the organization can point the agent at any device its host can reach. The operator of the agent has only one switch, `SP_EGRESS_ALLOW_PRIVATE=false`, which blocks all of the LAN.

Wanted: the WAN stays unrestricted, the LAN is blocked by default, and the operator lists the networks the agent may reach. The list is set on the agent only. The server never sends it and never widens it.

## Decisions

- **New agents are restricted from the first release with this change.** Existing agents keep today's behaviour until **1 July 2027**, with a warning.
- **The end of the grace period is a release, not a clock.** The first release published on or after 1 July 2027 changes the default. An agent never changes behaviour on its own at midnight: it does when it upgrades. The date is a constant used in the warning texts only. The switch itself is `specs/backlog/2026-12-27-05-agent-lan-allowlist-end-of-grace.md`.
- **The agent decides whether it is new, from its own keys**, not from the server nor from a flag in the enrollment command.
- **Accepting the LAN is one setting on the agent.** The dashboard explains it and gives the line to paste. It has no button to accept: that would let the server widen the access.

## Proposal

### 1. Setting

`SP_AGENT_ALLOWED_NETWORKS`, comma-separated, IPv4 and IPv6 CIDR, for example `192.168.1.0/24,10.0.5.10/32,fd00:1::/64`:

- `all`: every address, exactly today's behaviour. It cannot be combined with other entries.
- `none`: no non-public address.
- Any other value is a list. An invalid entry, or a prefix with host bits set, fails the start with a message naming the entry, as `DiscoveryPrefixes` does (`server/internal/config/agent_discovery.go`).
- An empty value is the same as unset.

Loopback and link-local (including `169.254.169.254`) have no special case: they are non-public, so they are refused unless listed or `all`. `SP_AGENT_DISCOVERY_CIDRS` stays a separate list, and a scan already skips the targets the guard refuses (`server/internal/discovery/scanner.go`).

### 2. Which policy applies

First match wins:

1. `SP_AGENT_ALLOWED_NETWORKS`
2. `SP_EGRESS_ALLOW_PRIVATE` (`true` = `all`, `false` = `none`). Both set and contradictory: the first wins, with a warning.
3. The identity carries the marker of section 3: `none`.
4. Otherwise (an agent enrolled before this change): `all`, with the warning of section 5.

Server roles other than `agent` do not change.

### 3. Marker

`backend.Identity` (`server/internal/checkworker/backend/ws.go`) gets `lanRestricted bool` (`json:"lanRestricted,omitempty"`). `agentmode.Run` sets it only where it generates fresh keys. It is stored with the keys, so:

- a value of `SP_AGENT_KEYS` copied from an older agent has no marker and stays open; one copied from a new agent keeps it;
- an agent that enrolls again with its existing keys (`dialReconnectOrEnroll`) keeps its state;
- key rotation must preserve it, both on the agent and with `solidping agent keys rotate`.

Known limit: an older binary that rewrites the keys file drops the field. The install commands of section 6 write the setting explicitly, so they do not depend on the marker.

The policy is resolved after the identity is loaded and before `checkworker.NewAgentCheckWorker` builds the guard (`newEgressGuard`).

### 4. Guard

`egress.Guard` gets an allowlist of prefixes, applied where addresses are judged (`isNonPublic`), so pinned dials, redirects, the `Control` hook, `CheckHost` and the browser's egress proxy all follow it. IPv4-mapped, NAT64 and 6to4 addresses are unwrapped before the comparison, as in `isNonPublicAddr`.

`Enforcing()` also turns off things that are not LAN access. Go through every caller and split the two meanings:

- **Unix sockets, the Docker socket, systemd, the `host` check**: they reach the agent's own host, not the LAN. On a restricted agent they keep working as today, sockets still subject to their own allowlists (`Checkers.UnixSocketPaths`, `Checkers.DockerSocketPaths`). They stay refused on SaaS shared workers.
- **In-cluster Kubernetes**: `SP_K8S_ALLOW_IN_CLUSTER=true` on the agent is the operator's consent for that API server address.
- **HTTP proxy**: unchanged. A restricted agent ignores `HTTP_PROXY` / `HTTPS_PROXY` for its checks and logs the existing warning, since a proxy hides the destination. The warning names `SP_AGENT_ALLOWED_NETWORKS=all`.

The agent's own connection to its server is not a check and is never filtered, even when the server is on the LAN.

With SSH and SOCKS5 tunnels, only the first hop is filtered, as today. The docs say so: allowing a bastion allows what it can reach.

On an agent, `DeniedError` names the host and `SP_AGENT_ALLOWED_NETWORKS`, not `SP_EGRESS_ALLOW_PRIVATE`. It still never contains the resolved address.

### 5. Warning until 1 July 2027

For an agent in case 4 of section 2:

> Starting July 1, 2027, you will need to explicitly allow this agent to reach your local network. Set SP_AGENT_ALLOWED_NETWORKS on the agent to the networks it may reach, or to "all" to keep the current behavior.

- In the agent's log, one `WARN` at each start.
- In the dashboard: a banner on the private locations page while at least one agent is concerned, a warning on the location page and on the agent page. Each one gives the setting to add. Not dismissible: it goes away when the setting is added.
- In the changelog and in the docs.

### 6. Report and install commands

- The agent reports its policy on the `describe` frame, falling back to the claim frame like `Version` does: `lanAccess: {mode, networks}`, where `mode` is `all`, `none`, `list` or `default-all` (case 4). Informational and read-only: nothing on the server sends it back to an agent. Absent (an older agent) shows as "not reported", with the same warning.
- It is exposed on the agent in the REST API and `openapi.yaml`, and shown on the agent and location pages.
- `AgentInstallOptions` (`web/dash0/src/components/shared/agent-install-options.tsx`) and the token dialog get a "Local networks" field that fills `SP_AGENT_ALLOWED_NETWORKS` in every command (Docker, compose, Kubernetes, Linux). Empty writes `none`, so the choice is visible.
- **Adding an agent to an existing location**: agents of a location share its checks, so a restricted agent next to an open one makes LAN checks fail every other time and opens incidents. The field is pre-filled with what the online agents of the location report (`default-all` pre-fills `all`), and the location page warns when its agents have different access.
- `install.sh` in the `packages` repository needs an option for the setting. Until it has one, the Linux tab shows the line to add to the environment file.

## Out of scope

- The Android app (a field in its settings, needed before it embeds a version with this change) and the ESP32 firmware (its own marker, setting and filter): separate issues in their repositories.

## Acceptance criteria

- [ ] An agent with keys written before this change reaches a private target with no setting, logs the warning, and reports `default-all`.
- [ ] An agent that generates its keys refuses the same target with no setting, and reaches a public one.
- [ ] With `192.168.1.0/24`, it reaches an address of that range and refuses one outside it, including through a redirect and through a name that resolves to a private address.
- [ ] `all`, `none`, both variables set, and an invalid entry behave as described.
- [ ] The marker survives a key rotation and a new enrollment with the same keys, and an `SP_AGENT_KEYS` round trip.
- [ ] Docker socket, Unix socket and systemd checks run on a restricted agent, and stay refused on a SaaS worker (positive and negative tests).
- [ ] No frame from the server can change the policy.
- [ ] A refused check names `SP_AGENT_ALLOWED_NETWORKS` and never the resolved address.
- [ ] Playwright: the banner and the location warning appear for a `default-all` agent and not for a configured one; the register wizard pre-fills the setting for an existing location.
- [ ] Docs: `features/private-locations`, `configuration/egress-policy`, `configuration/index` and their translations, `wiki/features/deported-agents.md`.
