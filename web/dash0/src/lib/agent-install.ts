// The command that installs a private-location agent on a Linux host without
// Docker (issue #1873): the public installer of the solidping/packages
// repository, with its --agent-* options.

export const INSTALL_SCRIPT_URL = "https://solidping.io/install.sh";

// The installer and the agent refuse a cleartext server unless told otherwise,
// this machine's own loopback aside.
function needsAllowInsecure(origin: string): boolean {
  const url = URL.canParse(origin) ? new URL(origin) : null;
  if (url?.protocol !== "http:") return false;
  return !(url.hostname === "localhost" || url.hostname === "[::1]" || url.hostname.startsWith("127."));
}

export function linuxInstallCommand(origin: string, token: string): string {
  const options = [`--agent-server ${origin}`, `--agent-token ${token}`];
  if (needsAllowInsecure(origin)) options.push("--agent-allow-insecure");
  return `curl -fsSL ${INSTALL_SCRIPT_URL} | sh -s -- \\\n  ${options.join(" \\\n  ")}`;
}
