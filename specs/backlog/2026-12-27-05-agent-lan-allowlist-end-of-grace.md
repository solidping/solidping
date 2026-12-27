# End of the grace period: every private agent blocks the LAN by default

Do not start before **1 July 2027**. Follows `2026-12-27-04-agent-lan-allowlist.md`. Ship it in the first release published on or after that date.

## Problem

Agents enrolled before the LAN allowlist keep an unrestricted LAN, with a warning that announces 1 July 2027. This change applies what the warning says.

## Proposal

- An agent with neither `SP_AGENT_ALLOWED_NETWORKS` nor `SP_EGRESS_ALLOW_PRIVATE` refuses non-public addresses, whatever its keys file says. The `lanRestricted` marker is no longer read.
- The startup log keeps a `WARN` for an agent that has no setting and no marker: its LAN checks now fail, and it names the setting.
- The dashboard banner becomes "This agent no longer reaches your local network", for the agents that report no explicit setting and have checks refused.
- Marked as a breaking change in the changelog, with the line to add. Docs and translations lose the grace period.

## Before starting

- Count the agents that still report `default-all` on the hosted service, and contact their owners at least a month before the release.
- The Android app and the ESP32 firmware must have shipped their own setting.

## Acceptance criteria

- [ ] An agent with old keys and no setting refuses a private target and reaches a public one.
- [ ] The same agent with `SP_AGENT_ALLOWED_NETWORKS=all` or `SP_EGRESS_ALLOW_PRIVATE=true` behaves as before.
