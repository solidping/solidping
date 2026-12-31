import type { AgentInfo } from "@/api/hooks";
import { followsServerVersion } from "@/components/shared/agent-version";

// Which networks the checks of a private-location agent may reach. It is
// set on the agent (spec 2026-12-27-04): the dashboard shows what the agent
// reports and gives the line to paste, it never changes it.

export const LAN_SETTING = "SP_AGENT_ALLOWED_NETWORKS";

type Agent = Pick<AgentInfo, "status" | "lanAccess" | "description">;
type ReportingAgent = Agent & Pick<AgentInfo, "version">;

/**
 * Whether the operator of an agent still has to choose: the agent reaches every
 * network by default, or is too old to say. Not another program (an ESP32
 * board), which does not have the setting.
 */
export function needsLanSetting(agent: Agent): boolean {
  if (agent.status !== "active" || !followsServerVersion(agent)) return false;
  return !agent.lanAccess || agent.lanAccess.mode === "default-all";
}

const KEYWORDS = ["public", "private"];

/** The entries of the setting, always in the same order: keywords first. */
function joinEntries(entries: Iterable<string>): string {
  const all = [...new Set(entries)];
  return [
    ...KEYWORDS.filter((keyword) => all.includes(keyword)),
    ...all.filter((entry) => !KEYWORDS.includes(entry)).sort(),
  ].join(",");
}

/** The value of the setting that gives the access an agent has. An agent too
 * old to report it reaches everything; undefined when nobody knows. */
export function lanSettingOf(agent: Agent): string | undefined {
  switch (agent.lanAccess?.mode) {
    case "list":
      return joinEntries(agent.lanAccess.networks);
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

/** The value that gives an agent everything these agents reach together. */
function widestSetting(agents: Agent[]): string {
  const settings = agents.map(lanSettingOf).filter((setting) => setting !== undefined);
  if (settings.includes("all")) return "all";
  return joinEntries(settings.flatMap((setting) => setting.split(",")));
}

/** Whether an agent said which networks it reaches, or is old enough not to.
 * An agent is listed as soon as it enrolls, before its first report. */
export function hasReportedLanAccess(agent: ReportingAgent): boolean {
  return Boolean(agent.lanAccess || agent.version);
}

export interface LanMismatch<T> {
  /** The value that gives every agent the access of the widest ones. */
  setting: string;
  /** The active agents that have another one. */
  agents: T[];
}

/**
 * What to change so that the agents of one location reach the same networks,
 * undefined when they do. Left out: an agent without the setting (an ESP32
 * board), and one that has not reported yet.
 */
export function lanMismatch<T extends ReportingAgent & Pick<AgentInfo, "online">>(
  agents: T[],
): LanMismatch<T> | undefined {
  const compared = agents.filter(
    (agent) => agent.status === "active" && hasReportedLanAccess(agent) && lanSettingOf(agent) !== undefined,
  );
  if (!hasLanMismatch(compared)) return undefined;

  const online = compared.filter((agent) => agent.online);
  const setting = widestSetting(online.length > 0 ? online : compared);
  return { setting, agents: compared.filter((agent) => lanSettingOf(agent) !== setting) };
}

/** What to propose for a new agent of a location: everything its online agents
 * reach, "" when none is online. */
export function locationLanSetting(agents: AgentInfo[], region: string): string {
  return widestSetting(
    agents.filter((agent) => agent.status === "active" && agent.online && agent.region === region),
  );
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
 * The value to write in the install commands for what the user typed: "public"
 * when empty. Null when the agent would refuse it (which also keeps anything
 * but a keyword or a network out of a shell command).
 */
export function normalizeLanSetting(input: string): string | null {
  const entries = input
    .split(",")
    .map((entry) => entry.trim())
    .map((entry) => (["all", ...KEYWORDS].includes(entry.toLowerCase()) ? entry.toLowerCase() : entry))
    .filter((entry) => entry !== "");
  if (entries.length === 0) return input.trim() === "" ? "public" : null;
  if (entries.length === 1 && entries[0] === "all") return "all";
  return entries.every((entry) => KEYWORDS.includes(entry) || isNetwork(entry)) ? entries.join(",") : null;
}

/** Whether a value of the setting leaves the internet out. */
export function refusesPublic(setting: string): boolean {
  return setting !== "all" && !setting.split(",").includes("public");
}
