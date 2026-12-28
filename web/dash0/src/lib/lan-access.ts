import type { AgentInfo } from "@/api/hooks";
import { followsServerVersion } from "@/components/shared/agent-version";

// Which local networks the checks of a private-location agent may reach. It is
// set on the agent (spec 2026-12-27-04): the dashboard shows what the agent
// reports and gives the line to paste, it never changes it.

export const LAN_SETTING = "SP_AGENT_ALLOWED_NETWORKS";

type Agent = Pick<AgentInfo, "status" | "lanAccess" | "description">;

/**
 * Whether the operator of an agent still has to choose: the agent reaches every
 * network by default, or is too old to say. Not another program (an ESP32
 * board), which does not have the setting.
 */
export function needsLanSetting(agent: Agent): boolean {
  if (agent.status !== "active" || !followsServerVersion(agent)) return false;
  return !agent.lanAccess || agent.lanAccess.mode === "default-all";
}

/** The value of the setting that gives the access an agent has. An agent too
 * old to report it reaches everything; undefined when nobody knows. */
export function lanSettingOf(agent: Agent): string | undefined {
  switch (agent.lanAccess?.mode) {
    case "none":
      return "none";
    case "list":
      return [...agent.lanAccess.networks].sort().join(",");
    case "all":
    case "default-all":
      return "all";
    default:
      return followsServerVersion(agent) ? "all" : undefined;
  }
}

/** Whether the active agents of a location reach different networks. */
export function hasLanMismatch(agents: Agent[]): boolean {
  const settings = agents
    .filter((agent) => agent.status === "active")
    .map(lanSettingOf)
    .filter((setting) => setting !== undefined);
  return new Set(settings).size > 1;
}

/** What to propose for a new agent of a location: everything its online agents
 * reach, "" when none is online. */
export function locationLanSetting(agents: AgentInfo[], region: string): string {
  const settings = agents
    .filter((agent) => agent.status === "active" && agent.online && agent.region === region)
    .map(lanSettingOf)
    .filter((setting) => setting !== undefined);

  if (settings.includes("all")) return "all";
  const networks = new Set(settings.filter((setting) => setting !== "none").flatMap((s) => s.split(",")));
  if (networks.size > 0) return [...networks].sort().join(",");
  return settings.length > 0 ? "none" : "";
}

function isNetwork(entry: string): boolean {
  const [address, bits, ...rest] = entry.split("/");
  if (rest.length > 0 || !/^\d{1,3}$/.test(bits ?? "")) return false;

  if (address.includes(":")) {
    // An IPv4 network in IPv6 clothes is refused: write it as IPv4.
    if (/^::ffff:/i.test(address)) return false;
    return /^[0-9a-f:.]+$/i.test(address) && URL.canParse(`http://[${address}]/`) && Number(bits) <= 128;
  }

  const parts = address.split(".");
  if (parts.length !== 4 || Number(bits) > 32) return false;
  if (!parts.every((part) => /^(0|[1-9]\d{0,2})$/.test(part) && Number(part) <= 255)) return false;

  // The agent refuses to start when bits are set after the prefix.
  const value = parts.reduce((sum, part) => sum * 256 + Number(part), 0);
  return value % 2 ** (32 - Number(bits)) === 0;
}

/**
 * The value to write in the install commands for what the user typed: "none"
 * when empty. Null when the agent would refuse it (which also keeps anything
 * but a network out of a shell command).
 */
export function normalizeLanSetting(input: string): string | null {
  const entries = input
    .split(",")
    .map((entry) => entry.trim())
    .filter((entry) => entry !== "");
  if (entries.length === 0) return input.trim() === "" ? "none" : null;
  if (entries.length === 1 && ["all", "none"].includes(entries[0].toLowerCase())) return entries[0].toLowerCase();
  return entries.every(isNetwork) ? entries.join(",") : null;
}
