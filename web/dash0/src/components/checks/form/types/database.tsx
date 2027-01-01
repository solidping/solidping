import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { CheckTypeModule } from "./index";
import type { CheckConfig, CheckTypeFieldsProps, FieldErrors } from "./common";
import { getConfigField, validationMessage } from "./common";
import { useCheckFormFields } from "./context";
import { HostPortField } from "./host-port-field";
import { TextField } from "./text-field";
import {
  SocketTargetSwitch,
  socketRequired,
  useShowTargetSwitch,
  type SocketTargetMode,
} from "./socket-target";

const hostRequired = (host: string): FieldErrors =>
  host ? [] : [{ name: "host", message: validationMessage("hostRequired") }];

// ── SQL databases: postgresql / mysql / mssql / oracle ──
export interface SqlDbState {
  host: string;
  port: string;
  username: string;
  password: string;
  database: string;
  query: string;
  // Unix socket target (postgresql and mysql): `socket` replaces host and port.
  targetMode: SocketTargetMode;
  socket: string;
}

export const sqlDatabaseModule: CheckTypeModule<SqlDbState> = {
  types: ["postgresql", "mysql", "mssql", "oracle"],
  ownedKeys: [
    "host",
    "port",
    "socket",
    "username",
    "password",
    "database",
    "query",
  ],
  fromConfig: (config) => ({
    targetMode: getConfigField(config, "socket") ? "socket" : "host",
    socket: getConfigField(config, "socket"),
    host: getConfigField(config, "host"),
    port: getConfigField(config, "port"),
    username: getConfigField(config, "username"),
    password: getConfigField(config, "password"),
    database: getConfigField(config, "database"),
    query: getConfigField(config, "query"),
  }),
  toConfig: (state) => {
    const cfg: CheckConfig = {};
    const socketMode = state.targetMode === "socket";
    if (socketMode) {
      if (state.socket) cfg.socket = state.socket;
    } else {
      if (state.host) cfg.host = state.host;
      if (state.port) cfg.port = parseInt(state.port, 10);
    }
    if (state.username) cfg.username = state.username;
    if (state.password) cfg.password = state.password;
    if (state.database) cfg.database = state.database;
    if (state.query) cfg.query = state.query;
    return {
      config: cfg,
      errors: socketMode
        ? socketRequired(state.socket)
        : hostRequired(state.host),
    };
  },
  Fields: SqlDbFields,
};

function SqlDbFields({
  state,
  onChange,
  errors,
}: CheckTypeFieldsProps<SqlDbState>) {
  const { type } = useCheckFormFields();
  const { t } = useTranslation("checks");
  const isMysql = type === "mysql";
  const switchShown = useShowTargetSwitch(state.targetMode);
  const showSwitch = (type === "postgresql" || isMysql) && switchShown;
  const socketMode = showSwitch && state.targetMode === "socket";
  return (
    <>
      {showSwitch && (
        <SocketTargetSwitch
          prefix={isMysql ? "mysql" : "postgres"}
          mode={state.targetMode}
          socket={state.socket}
          placeholder={
            isMysql
              ? "/run/mysqld/mysqld.sock"
              : "/var/run/postgresql/.s.PGSQL.5432"
          }
          errors={errors}
          onModeChange={(targetMode) => onChange({ ...state, targetMode })}
          onSocketChange={(socket) => onChange({ ...state, socket })}
        />
      )}
      {!socketMode && (
        <HostPortField
          state={state}
          onChange={onChange}
          hostPlaceholder="db.example.com"
          portPlaceholder={isMysql ? "3306" : "5432"}
        />
      )}
      <TextField
        id="username"
        label={t("form.username")}
        placeholder={isMysql ? "root" : "postgres"}
        value={state.username}
        onChange={(username) => onChange({ ...state, username })}
      />
      <TextField
        id="password"
        label={t("form.passwordOptional")}
        type="password"
        value={state.password}
        onChange={(password) => onChange({ ...state, password })}
      />
      <TextField
        id="database"
        label={t("form.databaseOptional")}
        placeholder={isMysql ? "mysql" : "postgres"}
        value={state.database}
        onChange={(database) => onChange({ ...state, database })}
      />
      <TextField
        id="query"
        label={t("form.queryOptional")}
        placeholder="SELECT 1"
        value={state.query}
        onChange={(query) => onChange({ ...state, query })}
      />
    </>
  );
}

// ── Redis ──
export interface RedisState {
  host: string;
  port: string;
  password: string;
  database: string;
  targetMode: SocketTargetMode;
  socket: string;
}

export const redisModule: CheckTypeModule<RedisState> = {
  types: ["redis"],
  ownedKeys: ["host", "port", "socket", "password", "database"],
  fromConfig: (config) => ({
    targetMode: getConfigField(config, "socket") ? "socket" : "host",
    socket: getConfigField(config, "socket"),
    host: getConfigField(config, "host"),
    port: getConfigField(config, "port"),
    password: getConfigField(config, "password"),
    database: getConfigField(config, "database"),
  }),
  toConfig: (state) => {
    const cfg: CheckConfig = {};
    const socketMode = state.targetMode === "socket";
    if (socketMode) {
      if (state.socket) cfg.socket = state.socket;
    } else {
      if (state.host) cfg.host = state.host;
      if (state.port) cfg.port = parseInt(state.port, 10);
    }
    if (state.password) cfg.password = state.password;
    if (state.database) cfg.database = parseInt(state.database, 10);
    return {
      config: cfg,
      errors: socketMode
        ? socketRequired(state.socket)
        : hostRequired(state.host),
    };
  },
  Fields: RedisFields,
};

function RedisFields({
  state,
  onChange,
  errors,
}: CheckTypeFieldsProps<RedisState>) {
  const { t } = useTranslation("checks");
  const showSwitch = useShowTargetSwitch(state.targetMode);
  const socketMode = showSwitch && state.targetMode === "socket";
  return (
    <>
      {showSwitch && (
        <SocketTargetSwitch
          prefix="redis"
          mode={state.targetMode}
          socket={state.socket}
          placeholder="/run/redis/redis.sock"
          errors={errors}
          onModeChange={(targetMode) => onChange({ ...state, targetMode })}
          onSocketChange={(socket) => onChange({ ...state, socket })}
        />
      )}
      {!socketMode && (
        <HostPortField
          state={state}
          onChange={onChange}
          hostPlaceholder="redis.example.com"
          portPlaceholder="6379"
        />
      )}
      <TextField
        id="password"
        label={t("form.passwordOptional")}
        type="password"
        value={state.password}
        onChange={(password) => onChange({ ...state, password })}
      />
      <TextField
        id="database"
        label={t("form.redisDatabaseOptional")}
        type="number"
        placeholder="0"
        min={0}
        max={15}
        value={state.database}
        onChange={(database) => onChange({ ...state, database })}
      />
    </>
  );
}

// ── MongoDB ──
export interface MongoState {
  targetMode: SocketTargetMode;
  socket: string;
  host: string;
  port: string;
  username: string;
  password: string;
  database: string;
}

export const mongodbModule: CheckTypeModule<MongoState> = {
  types: ["mongodb"],
  ownedKeys: ["host", "port", "socket", "username", "password", "database"],
  fromConfig: (config) => ({
    targetMode: getConfigField(config, "socket") ? "socket" : "host",
    socket: getConfigField(config, "socket"),
    host: getConfigField(config, "host"),
    port: getConfigField(config, "port"),
    username: getConfigField(config, "username"),
    password: getConfigField(config, "password"),
    database: getConfigField(config, "database"),
  }),
  toConfig: (state) => {
    const cfg: CheckConfig = {};
    const socketMode = state.targetMode === "socket";
    if (socketMode) {
      if (state.socket) cfg.socket = state.socket;
    } else {
      if (state.host) cfg.host = state.host;
      if (state.port) cfg.port = parseInt(state.port, 10);
    }
    if (state.username) cfg.username = state.username;
    if (state.password) cfg.password = state.password;
    if (state.database) cfg.database = state.database;
    return {
      config: cfg,
      errors: socketMode
        ? socketRequired(state.socket)
        : hostRequired(state.host),
    };
  },
  Fields: MongoFields,
};

function MongoFields({
  state,
  onChange,
  errors,
}: CheckTypeFieldsProps<MongoState>) {
  const { t } = useTranslation("checks");
  const showSwitch = useShowTargetSwitch(state.targetMode);
  const socketMode = showSwitch && state.targetMode === "socket";
  return (
    <>
      {showSwitch && (
        <SocketTargetSwitch
          prefix="mongodb"
          mode={state.targetMode}
          socket={state.socket}
          placeholder="/tmp/mongodb-27017.sock"
          errors={errors}
          onModeChange={(targetMode) => onChange({ ...state, targetMode })}
          onSocketChange={(socket) => onChange({ ...state, socket })}
        />
      )}
      {!socketMode && (
        <HostPortField
          state={state}
          onChange={onChange}
          hostPlaceholder="mongo.example.com"
          portPlaceholder="27017"
        />
      )}
      <TextField
        id="username"
        label={t("form.usernameOptional")}
        placeholder="admin"
        value={state.username}
        onChange={(username) => onChange({ ...state, username })}
      />
      <TextField
        id="password"
        label={t("form.passwordOptional")}
        type="password"
        value={state.password}
        onChange={(password) => onChange({ ...state, password })}
      />
      <TextField
        id="database"
        label={t("form.databaseOptional")}
        placeholder="admin"
        value={state.database}
        onChange={(database) => onChange({ ...state, database })}
      />
    </>
  );
}

// ── RabbitMQ ──
export interface RabbitmqState {
  host: string;
  port: string;
  username: string;
  password: string;
  vhost: string;
  queue: string;
  tls: boolean;
  mode: string;
  managementPort: string;
  memoryUsedWarning: string;
  memoryUsedCritical: string;
  diskFreeWarning: string;
  diskFreeCritical: string;
}

export const rabbitmqModule: CheckTypeModule<RabbitmqState> = {
  types: ["rabbitmq"],
  ownedKeys: [
    "host",
    "port",
    "username",
    "password",
    "vhost",
    "queue",
    "tls",
    "tls_verify",
    "mode",
    "managementPort",
    "memoryUsedWarning",
    "memoryUsedCritical",
    "diskFreeWarning",
    "diskFreeCritical",
  ],
  fromConfig: (config) => ({
    host: getConfigField(config, "host"),
    port: getConfigField(config, "port"),
    username: getConfigField(config, "username"),
    password: getConfigField(config, "password"),
    vhost: getConfigField(config, "vhost"),
    queue: getConfigField(config, "queue"),
    // The stored key is `tls` (RabbitMQConfig.TLS); `tls_verify` is only a
    // legacy spelling this form used to seed from. Reading `tls` FIRST matters:
    // seeding from `tls_verify` alone left the box unchecked for a TLS-enabled
    // check, and since `tls` is a key this module owns, the next save dropped
    // it — silently turning TLS off.
    tls:
      getConfigField(config, "tls") === "true" ||
      getConfigField(config, "tls_verify") === "true",
    mode: getConfigField(config, "mode") || "amqp",
    managementPort: getConfigField(config, "managementPort"),
    memoryUsedWarning: getConfigField(config, "memoryUsedWarning"),
    memoryUsedCritical: getConfigField(config, "memoryUsedCritical"),
    diskFreeWarning: getConfigField(config, "diskFreeWarning"),
    diskFreeCritical: getConfigField(config, "diskFreeCritical"),
  }),
  toConfig: (state) => {
    const cfg: CheckConfig = {};
    if (state.host) cfg.host = state.host;
    if (state.port) cfg.port = parseInt(state.port, 10);
    if (state.username) cfg.username = state.username;
    if (state.password) cfg.password = state.password;
    if (state.tls) cfg.tls = true;
    if (state.mode && state.mode !== "amqp") cfg.mode = state.mode;

    if (state.mode === "management") {
      if (state.managementPort)
        cfg.managementPort = parseInt(state.managementPort, 10);
      if (state.memoryUsedWarning)
        cfg.memoryUsedWarning = state.memoryUsedWarning;
      if (state.memoryUsedCritical)
        cfg.memoryUsedCritical = state.memoryUsedCritical;
      if (state.diskFreeWarning) cfg.diskFreeWarning = state.diskFreeWarning;
      if (state.diskFreeCritical) cfg.diskFreeCritical = state.diskFreeCritical;
    } else {
      // Vhost and Queue are AMQP-only (the backend inspects a queue, scoped
      // to a vhost, over AMQP only) and are hidden from the form in
      // management mode; keep them out of a management-mode payload too.
      if (state.vhost) cfg.vhost = state.vhost;
      if (state.queue) cfg.queue = state.queue;
    }

    return { config: cfg, errors: hostRequired(state.host) };
  },
  Fields: RabbitmqFields,
};

function RabbitmqFields({
  state,
  onChange,
}: CheckTypeFieldsProps<RabbitmqState>) {
  const { t } = useTranslation("checks");
  const isManagement = state.mode === "management";

  return (
    <>
      <div className="space-y-2">
        <Label>{t("form.host")}</Label>
        <div className="flex gap-2">
          <Input
            id="host"
            type="text"
            placeholder="rabbitmq.example.com"
            value={state.host}
            onChange={(e) => onChange({ ...state, host: e.target.value })}
            className="flex-1"
            data-testid="check-host-input"
          />
          {isManagement ? (
            <Input
              id="managementPort"
              type="number"
              placeholder="15672"
              value={state.managementPort}
              onChange={(e) =>
                onChange({ ...state, managementPort: e.target.value })
              }
              className="w-24"
              data-testid="check-rabbitmq-management-port-input"
            />
          ) : (
            <Input
              id="port"
              type="number"
              placeholder="5672"
              value={state.port}
              onChange={(e) => onChange({ ...state, port: e.target.value })}
              className="w-24"
              data-testid="check-port-input"
            />
          )}
        </div>
      </div>
      <div className="space-y-2">
        <Label htmlFor="rabbitmqMode">{t("rabbitmq.mode")}</Label>
        <Select
          value={state.mode}
          onValueChange={(mode) => onChange({ ...state, mode })}
        >
          <SelectTrigger
            id="rabbitmqMode"
            data-testid="check-rabbitmq-mode-select"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="amqp">{t("rabbitmq.modeAmqp")}</SelectItem>
            <SelectItem value="management">
              {t("rabbitmq.modeManagement")}
            </SelectItem>
          </SelectContent>
        </Select>
      </div>
      <TextField
        id="username"
        label={t("form.username")}
        placeholder="guest"
        value={state.username}
        onChange={(username) => onChange({ ...state, username })}
      />
      <TextField
        id="password"
        label={t("form.passwordOptional")}
        type="password"
        value={state.password}
        onChange={(password) => onChange({ ...state, password })}
      />
      {!isManagement && (
        <TextField
          id="vhost"
          label={t("form.virtualHostOptional")}
          placeholder="/"
          value={state.vhost}
          onChange={(vhost) => onChange({ ...state, vhost })}
        />
      )}
      {!isManagement && (
        <TextField
          id="queue"
          label={t("form.queueOptional")}
          placeholder="my-queue"
          value={state.queue}
          onChange={(queue) => onChange({ ...state, queue })}
        />
      )}
      {isManagement && (
        <>
          <div className="grid grid-cols-2 gap-4">
            <TextField
              id="rabbitmqMemoryWarning"
              label={t("rabbitmq.memoryWarning")}
              placeholder={t("rabbitmq.memoryWarningPlaceholder")}
              value={state.memoryUsedWarning}
              data-testid="check-rabbitmq-memory-warning-input"
              onChange={(memoryUsedWarning) => onChange({ ...state, memoryUsedWarning })}
            />
            <TextField
              id="rabbitmqMemoryCritical"
              label={t("rabbitmq.memoryCritical")}
              placeholder={t("rabbitmq.memoryCriticalPlaceholder")}
              value={state.memoryUsedCritical}
              data-testid="check-rabbitmq-memory-critical-input"
              onChange={(memoryUsedCritical) => onChange({ ...state, memoryUsedCritical })}
            />
          </div>
          <p className="text-xs text-muted-foreground">
            {t("rabbitmq.memoryThresholdHelp")}
          </p>
          <div className="grid grid-cols-2 gap-4">
            <TextField
              id="rabbitmqDiskWarning"
              label={t("rabbitmq.diskWarning")}
              placeholder="20GiB"
              value={state.diskFreeWarning}
              data-testid="check-rabbitmq-disk-warning-input"
              onChange={(diskFreeWarning) => onChange({ ...state, diskFreeWarning })}
            />
            <TextField
              id="rabbitmqDiskCritical"
              label={t("rabbitmq.diskCritical")}
              placeholder="5GiB"
              value={state.diskFreeCritical}
              data-testid="check-rabbitmq-disk-critical-input"
              onChange={(diskFreeCritical) => onChange({ ...state, diskFreeCritical })}
            />
          </div>
          <p className="text-xs text-muted-foreground">
            {t("rabbitmq.diskThresholdHelp")}
          </p>
        </>
      )}
      <div className="space-y-3">
        <label className="flex items-center gap-2">
          <Checkbox
            checked={state.tls}
            onCheckedChange={(v) => onChange({ ...state, tls: v === true })}
            data-testid="check-tls-checkbox"
          />
          <span className="text-sm">{t("form.useTls")}</span>
        </label>
      </div>
    </>
  );
}
