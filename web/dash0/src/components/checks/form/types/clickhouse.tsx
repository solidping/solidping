import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { Checkbox } from "@/components/ui/checkbox";
import type { CheckTypeModule } from "./index";
import type { CheckConfig, CheckTypeFieldsProps, FieldErrors } from "./common";
import { getConfigField, validationMessage } from "./common";
import { HostPortField } from "./host-port-field";
import { TextField } from "./text-field";

// ── ClickHouse (native protocol) ──
//
// Its own module rather than a member of `sqlDatabaseModule`: the native
// protocol carries a TLS toggle that moves the default port (9000 → 9440),
// which the shared SQL fields have no notion of.
export interface ClickhouseState {
  host: string;
  port: string;
  username: string;
  password: string;
  database: string;
  query: string;
  secure: boolean;
  tlsVerify: boolean;
}

export const clickhouseModule: CheckTypeModule<ClickhouseState> = {
  types: ["clickhouse"],
  ownedKeys: ["host", "port", "username", "password", "database", "query", "secure", "tls_verify"],
  fromConfig: (config) => ({
    host: getConfigField(config, "host"),
    port: getConfigField(config, "port"),
    username: getConfigField(config, "username"),
    password: getConfigField(config, "password"),
    database: getConfigField(config, "database"),
    query: getConfigField(config, "query"),
    secure: getConfigField(config, "secure") === "true",
    tlsVerify: getConfigField(config, "tls_verify") === "true",
  }),
  toConfig: (state) => {
    const cfg: CheckConfig = {};
    if (state.host) cfg.host = state.host;
    if (state.port) cfg.port = parseInt(state.port, 10);
    if (state.username) cfg.username = state.username;
    if (state.password) cfg.password = state.password;
    if (state.database) cfg.database = state.database;
    if (state.query) cfg.query = state.query;
    if (state.secure) cfg.secure = true;
    // Certificate verification is meaningless without TLS, and the backend
    // rejects the pair — keep the sent config consistent with the checkbox
    // being disabled below.
    if (state.secure && state.tlsVerify) cfg.tls_verify = true;
    return {
      config: cfg,
      errors: state.host
        ? []
        : ([{ name: "host", message: validationMessage("hostRequired") }] as FieldErrors),
    };
  },
  Fields: ClickhouseFields,
};

function ClickhouseFields({
  state,
  onChange,
  errors,
}: CheckTypeFieldsProps<ClickhouseState>) {
  const { t } = useTranslation("checks");
  return (
    <>
      <HostPortField
        state={state}
        onChange={onChange}
        errors={errors}
        hostPlaceholder="clickhouse.example.com"
        portPlaceholder={state.secure ? "9440" : "9000"}
      />
      <TextField
        id="username"
        label={t("form.usernameOptional")}
        placeholder="default"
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
        placeholder="default"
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
      <div className="space-y-3">
        <label className="flex items-center gap-2">
          <Checkbox
            checked={state.secure}
            onCheckedChange={(v) =>
              onChange({
                ...state,
                secure: v === true,
                tlsVerify: v === true && state.tlsVerify,
              })
            }
            data-testid="check-clickhouse-secure-checkbox"
          />
          <span className="text-sm">{t("clickhouse.useTlsNativeSecurePort")}</span>
        </label>
        <label className="flex items-center gap-2">
          <Checkbox
            checked={state.tlsVerify}
            disabled={!state.secure}
            onCheckedChange={(v) => onChange({ ...state, tlsVerify: v === true })}
            data-testid="check-clickhouse-tls-verify-checkbox"
          />
          <span
            className={cn("text-sm", !state.secure && "text-muted-foreground")}
          >
            {t("form.verifyTlsCertificate")}
          </span>
        </label>
      </div>
    </>
  );
}
