import type { TFunction } from "i18next";

/**
 * Labels of the per-type config keys, for the check form's list of unsaved
 * changes: config key (lower case, without underscores, since several keys
 * exist in both spellings) → the translation the form's own field uses. A
 * `type.key` entry wins over the plain key. Two translations are joined
 * ("Disk used (%), Warning"). `check-config-labels.test.ts` fails when a type
 * module owns a key that is missing here.
 */
const CONFIG_LABELS: Record<string, string | readonly string[]> = {
  ai: "misc.script",
  allservers: "game.allServers",
  allowedhosts: "misc.jsAllowedHosts",
  apikey: "game.apiKey",
  "reputation.apikey": "reputation.apiKey",
  baseline: "dnsChanges.baseline",
  basicauth: "form.username",
  blocklists: "dnsbl.blocklists",
  body: "http.requestBody",
  bodyassertions: "bodyAssertions",
  bodyexpect: "bodyAssertions",
  bodypattern: "bodyAssertions",
  bodypatternreject: "bodyAssertions",
  bodyreject: "bodyAssertions",
  brokercheckuid: "mqttListen.brokerCheck",
  brokers: "messaging.brokers",
  capturefailureresponse: "http.captureFailingResponse",
  checkauth: "mail.checkAuthSupport",
  checkblocklists: "misc.emailCheckBlocklists",
  checkexternallinks: "crawl.checkExternalLinks",
  checkmixedcontent: "crawl.checkMixedContent",
  cidrs: "lanScan.cidrs",
  community: "snmp.communityOptional",
  components: "vendorStatus.components",
  "health.components": "health.warnOnly",
  concurrency: "crawl.concurrency",
  connectionuid: "messaging.mqttIntegration",
  "freebox_line.connectionuid": "freeboxLine.connectionUid",
  containerid: "docker.containerName",
  containername: "docker.containerName",
  count: "network.burstCount",
  countretained: "mqttListen.countRetained",
  cpucriticalpercent: ["host.cpu", "host.critical"],
  cpuwarningpercent: ["host.cpu", "host.warning"],
  criticaldays: "form.criticalDaysLabel",
  criticalvalue: "prometheus.criticalThreshold",
  database: "form.databaseOptional",
  delayms: "crawl.delayMs",
  deliverycheckuid: "mail.deliveryCheck",
  deliveryto: "mail.deliveryCheck",
  detectchanges: "dnsChanges.detect",
  diskcriticalpercent: ["host.disk", "host.critical"],
  diskfreecritical: "rabbitmq.diskCritical",
  diskfreewarning: "rabbitmq.diskWarning",
  diskpath: "host.diskPath",
  diskwarningpercent: ["host.disk", "host.warning"],
  domain: "form.domain",
  edition: "game.edition",
  ehlodomain: "mail.ehloDomainOptional",
  endsession: "misc.rdpEndSession",
  env: "misc.jsEnv",
  exclude: "crawl.exclude",
  expect: "web.expectedPatternOptional",
  expectdata: "network.expectOptional",
  expectedfinalurl: "http.expectedFinalUrl",
  expectedfingerprint: "network.hostKeyFingerprintOptional",
  expectedips: "form.dnsExpectedIps",
  expectedstate: "systemd.expectedState",
  expectedstatus: "http.expectedStatus",
  expectedstatuscodes: "http.expectedStatus",
  expectedvalue: "snmp.expectedValueOptional",
  expectedvalues: "form.dnsExpectedValues",
  expectencoding: "network.expectEncoding",
  expectgreeting: "mail.expectedGreetingOptional",
  expectpattern: "network.expectOptional",
  expectstatus: "sip.expectStatus",
  failon: "crawl.failOn",
  followredirects: "http.followRedirects",
  format: "health.format",
  headerassertions: "headerAssertions",
  headers: "http.requestHeaders",
  host: "form.host",
  hostkeyfingerprint: "network.hostKeyFingerprintOptional",
  httpversion: "http.httpVersion",
  ignore: "health.ignore",
  include: "crawl.include",
  interval: "network.burstInterval",
  jitterms: "misc.jitterMsOptional",
  jsonpathassertions: "jsonAssertions",
  keyword: "web.keywordOptional",
  labels: "prometheus.labelsOptional",
  linktype: "freeboxLine.linkType",
  managementport: "form.port",
  match: "prometheus.multipleMatchingSeries",
  maxage: "health.maxAge",
  maxattenuationdb: "freeboxLine.maxAttenuationDb",
  maxavgrttms: "network.burstMaxAvgRtt",
  maxcpupercent: "game.maxCpuPercent",
  maxcrcerrorsperrun: "freeboxLine.maxCrcErrorsPerRun",
  maxdeliverydelay: "misc.emailMaxDeliveryDelay",
  maxdiskpercent: "game.maxDiskPercent",
  maxmemorypercent: "game.maxMemoryPercent",
  maxpacketlosspercent: "network.burstMaxLoss",
  maxpages: "crawl.maxPages",
  maxplayers: "game.maxPlayersOptional",
  maxrunduration: "crawl.maxRunDuration",
  maxrxpowermw: "freeboxLine.maxRxPowerMw",
  maxstratum: "misc.maxStratumOptional",
  mailfrom: "mail.mailFrom",
  memorycriticalpercent: ["host.memory", "host.critical"],
  memoryusedcritical: "rabbitmq.memoryCritical",
  memoryusedwarning: "rabbitmq.memoryWarning",
  memorywarningpercent: ["host.memory", "host.warning"],
  metadata: "grpc.metadata",
  method: "http.requestMethod",
  "domain.method": "form.lookupMethod",
  metric: "prometheus.metric",
  mindetections: "reputation.minDetections",
  minplayers: "game.minPlayersOptional",
  minrxpowermw: "freeboxLine.minRxPowerMw",
  minsnrmargindowndb: "freeboxLine.minSnrMarginDownDb",
  minsyncratedownkbps: "freeboxLine.minSyncRateDownKbps",
  mode: "prometheus.mode",
  nameserver: "form.dnsServerOptional",
  offsetcritms: "misc.offsetCriticalMs",
  offsetwarnms: "misc.offsetWarningMs",
  oid: "snmp.oid",
  onchange: "dnsChanges.onChange",
  onmissing: "prometheus.whenNothingMatches",
  operator: "snmp.operator",
  outputpaths: "messaging.mqttOutputPaths",
  packetsize: "network.burstPacketSize",
  pageslug: "vendorStatus.vendor",
  paiduntil: "form.paidUntilLabel",
  password: "network.password",
  port: "form.port",
  ports: "lanScan.ports",
  privatekey: "network.privateKeyOptionalPem",
  producetest: "messaging.testMessageProduction",
  provider: "reputation.provider",
  "vendor-status.provider": "vendorStatus.vendor",
  query: "form.queryOptional",
  queue: "form.queueOptional",
  recordtype: "form.recordType",
  redirecthostpolicy: "http.redirectHostPolicy",
  region: "misc.privateLocationRegion",
  requestpayload: "messaging.mqttRequestPayload",
  requesttopic: "messaging.mqttRequestTopic",
  requireauth: "misc.vncRequireAuth",
  requiredkim: "misc.emailRequireDkim",
  requiredmarc: "misc.emailRequireDmarc",
  requirenla: "misc.requireNla",
  requirepostquantum: "misc.requirePostQuantum",
  requirepostquantumcertificate: "misc.requirePostQuantumCertificate",
  requirespf: "misc.emailRequireSpf",
  respectrobots: "crawl.respectRobots",
  restartloopminrestarts: "docker.minRestarts",
  restartloopwindow: "docker.restartLoopWindow",
  reuseconnections: "http.reuseConnections",
  // Written with the SASL credentials, never picked on its own.
  saslmechanism: "messaging.saslUsernameOptional",
  saslpassword: "messaging.saslPasswordOptional",
  saslusername: "messaging.saslUsernameOptional",
  screenshot: "web.captureScreenshotOnFailure",
  script: "misc.script",
  secretheaders: "secretHeaders",
  secretmetadata: "grpc.secretMetadata",
  secrets: "misc.jsSecrets",
  secure: "clickhouse.useTlsNativeSecurePort",
  send: "web.sendOptional",
  senddata: "network.sendOptional",
  sendemail: "mail.sendProbeEmail",
  sendencoding: "network.sendEncoding",
  server: "game.serverOptional",
  servername: "misc.serverNameSniOptional",
  servicename: "grpc.serviceNameOptional",
  shareconnection: "messaging.mqttShareConnection",
  sitemap: "crawl.sitemap",
  sleepms: "misc.sleepDurationMs",
  socket: "network.socketPath",
  starttls: "mail.useStarttls",
  status: "misc.forcedStatusOptional",
  target: "dnsbl.target",
  testtarget: "network.socks5TestTargetOptional",
  thresholddays: "form.warningDaysLabel",
  tls: "form.useTls",
  tlsskipverify: "grpc.tlsSkipVerify",
  tlsverify: "form.verifyTlsCertificate",
  topic: "form.topic",
  transport: "sip.transport",
  ttl: "network.burstTtl",
  unit: "systemd.unit",
  unixsocket: "network.socketPath",
  url: "form.url",
  username: "form.username",
  verifyssl: "form.verifyTlsCertificate",
  version: "misc.version",
  vhost: "form.virtualHostOptional",
  waitforpath: "messaging.mqttWaitForPath",
  waitselector: "web.waitSelectorOptional",
  warningdays: "form.warningDaysLabel",
  warningvalue: "prometheus.warningThreshold",
};

const normalize = (key: string): string => key.toLowerCase().replace(/_/g, "");

/** The translation keys labelling a config key, or null when it has none. */
export function configLabelKeys(type: string, key: string): readonly string[] | null {
  const name = normalize(key);
  const found = CONFIG_LABELS[`${type}.${name}`] ?? CONFIG_LABELS[name];
  if (found === undefined) return null;
  return typeof found === "string" ? [found] : found;
}

/** "Slug (optional)" → "Slug". Some languages use full-width parentheses. */
export function withoutHint(label: string): string {
  return label.replace(/\s*[(（][^()（）]*[)）]\s*$/, "") || label;
}

/** "tlsSkipVerify", "tls_skip_verify" → "Tls skip verify". */
function humanize(key: string): string {
  const words = key
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/_/g, " ")
    .toLowerCase()
    .trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** The label of a config key, a readable form of the key when none is known
 * (plugin types, keys the form does not edit). */
export function configKeyLabel(type: string, key: string, t: TFunction): string {
  const keys = configLabelKeys(type, key);
  if (!keys) return humanize(key);
  return keys
    .map((k) => {
      const label = t(`checks:${k}`);
      return keys.length === 1 ? withoutHint(label) : label;
    })
    .join(", ");
}
