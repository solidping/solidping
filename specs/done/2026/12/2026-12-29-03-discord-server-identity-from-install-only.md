---
model: opus
effort: high
pr: own
---

# A Discord integration can be pointed at another organization's Discord server

## Problem

Found by the security scan of 2026-12-29 (finding N2).

**Severity: Medium.** Triggered by an admin of any organization, including one they have just created, or by a `user` of an organization that already has a Discord integration. They need the ID of a Discord server (guild) or channel where another organization installed SolidPing's bot. These IDs are not secret: every member of that server can read them.

All organizations of an instance share one Discord bot. Being allowed to use the bot in a server should come from the OAuth install, which proves that the person manages that server. Two paths skip that proof:

1. **Integration settings.** `checkCreateTypeConstraints` (`server/internal/handlers/integrations/service.go:872`) refuses a hand-made Slack or Teams integration but lets Discord through. `restoreServerOwnedSettings` (`service.go:1904`) keeps the Teams and Slack identity keys on an update, but not Discord's. So `guild_id` and `channel_id` are free text. Then:
   - `GetDestinations` (`server/internal/integrations/discord/service.go`, `ListGuildChannels`) lists the channels of that server that the bot can see, private ones included;
   - `DiscordSender.Send` (`server/internal/notifications/discord.go:58`) posts in the chosen channel with the shared bot.
2. **Per-check override.** `determineChannel` (`discord.go:91`) takes `channel_id` from the check's channel settings. `UpdateConnectionSettings` (`server/internal/handlers/checkchannels/service.go:238`) validates that override for Teams only, and a `user` can write it. Discord channel IDs are global, so the message can go to a channel of any server the bot is in.

Impact: one tenant reads the channel names of another tenant's Discord server and posts messages there under the name of the trusted SolidPing bot, for example a false incident with a link. It is the same class of flaw as GHSA-f2m3-h32r-f999 for Slack.

Webhook-only Discord integrations are not affected: the webhook URL is itself the proof.

## Proposal

1. Make the bot identity keys of a Discord integration server-owned: `guild_id`, `guild_name`, `bot_user_id`, `installed_by_user_id`. Only the OAuth install writes them.
   - `checkCreateTypeConstraints`: a hand-made Discord integration is accepted with a `webhook_url` only. Any server-owned key, or a `channel_id`, is a `VALIDATION_ERROR`.
   - `restoreServerOwnedSettings`: restore them on update, as for Slack.
   - Apply the same rule on every path that writes integration settings: REST, MCP, config as code, organization import.
2. Validate `channel_id` on write: it must be a channel of the integration's own guild, or a DM channel opened by `OpenDMDestination` for that integration. Refuse it when Discord cannot confirm it.
3. Validate the per-check override in `UpdateConnectionSettings` with the same rule, next to `validateMSTeamsBotOverride`, and on every other path that writes these settings.
4. Check again when sending, because rows written before the fix stay in the database: `sendViaBot` refuses a channel that is not in the integration's guild. Cache the answer so that an alert does not wait for one more Discord call, and treat a Discord outage as "use the last known answer", never as "allowed".
5. Existing rows: `installed_by_user_id` is not a proof, since it was free text too. Log a warning at startup for the Discord integrations whose guild has no trace of an install, and say in the changelog that they must be connected again. Do not delete anything.

## Tests

- Creating a Discord integration with a `guild_id` or `channel_id` is refused. Fails before the fix.
- Updating `guild_id` leaves the stored value unchanged. Fails before the fix.
- A per-check override naming a channel of another guild is refused with a `user` token. Fails before the fix.
- A row already in the database with a foreign channel: `Send` does not call Discord's message endpoint (fake Discord API).
- Positive controls: the OAuth install creates a working integration; picking another channel of the same guild works, on the integration and on a check; a DM destination works; a webhook integration is created and sends.
- The import and MCP paths refuse the same keys.

## To verify

- Which other paths write integration or check channel settings (bulk actions, templates, propagation, Terraform or Ansible through REST).
- Whether the replies in a Discord thread opened that way are recorded as comments in the sender's incident (`gateway_messages.go`, `ingestThreadComment`). If so, the fix also closes a read path.
