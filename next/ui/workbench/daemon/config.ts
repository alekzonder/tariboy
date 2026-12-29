import {
  Activity,
  Bot,
  FileClock,
  KeyRound,
  Mail,
  Network,
  SlidersHorizontal,
  Workflow,
} from "lucide-react";

type Setting = {
  key: string;
  label: string;
  initial: string;
  hint?: string;
  options?: string[];
  checkbox?: boolean;
  mode?: string;
  pattern?: RegExp;
  error?: string;
};
type Section = { name: string; icon: typeof Mail; fields: Setting[] };
export type Values = Record<string, string>;
const levels = ["debug", "info", "warn", "error"];
const duration = {
  pattern: /^(?:0|(?:\d+(?:\.\d+)?(?:h|m|s|ms|us|µs|ns))+)$/,
  error: "Enter a duration such as 15m or 1h30m.",
};
const size = {
  pattern: /^[1-9]\d*(?:[KMG]i?B|B)?$/i,
  error: "Enter a positive size such as 32KiB or 20MB.",
};
const path = {
  pattern: /^\//,
  error: "Enter an absolute path on this server.",
};
const cost = {
  pattern: /^\d+(?:\.\d+)?(?:e[+-]?\d+)?$/i,
  error: "Enter a nonnegative amount in USD.",
};
const count = {
  pattern: /^[1-9]\d*$/,
  error: "Enter a positive whole number.",
};
const days = {
  pattern: /^\d+$/,
  error: "Enter a whole number of days. Zero uses the default.",
};

export const sections: Section[] = [
  {
    name: "General",
    icon: SlidersHorizontal,
    fields: [
      {
        key: "thread_idle_timeout",
        label: "Thread idle timeout",
        initial: "15m",
        hint: "Unload idle threads that can resume.",
        ...duration,
      },
      {
        key: "base_dir",
        label: "Data directory",
        initial: "",
        hint: "Changing this selects a different installation.",
        ...path,
      },
      {
        key: "runtime_dir",
        label: "Runtime directory",
        initial: "/tmp",
        hint: "Parent directory for private sockets.",
        ...path,
      },
      {
        key: "shim_bin",
        label: "Shim executable",
        initial: "tariboy-shim",
        hint: "Starts and supervises each iteration.",
      },
      {
        key: "mail_bin",
        label: "Mail executable",
        initial: "tariboy-mail",
        hint: "Delivers agent mail.",
      },
    ],
  },
  {
    name: "Network",
    icon: Network,
    fields: [
      {
        key: "mode",
        label: "Access mode",
        initial: "local",
        options: ["local", "secure", "legacy"],
        hint: "Secure mode requires initialization on the host.",
      },
      {
        key: "listen",
        label: "Listen address",
        initial: "",
        hint: "Changing the address can disconnect this workspace.",
      },
      {
        key: "admin_listen",
        label: "Admin address",
        initial: "",
        mode: "secure",
        hint: "Use 127.0.0.1 and a separate port.",
      },
      {
        key: "token_file",
        label: "Token file",
        initial: "",
        mode: "legacy",
        hint: "Required for legacy TCP. Use a private file on the server.",
      },
      {
        key: "allowed_origins",
        label: "Allowed origins",
        initial: "",
        hint: "Exact origins separated by commas. Leave blank for same-origin access.",
      },
    ],
  },
  {
    name: "Sessions & TLS",
    icon: KeyRound,
    fields: [
      {
        key: "auth.idle",
        label: "Session idle timeout",
        initial: "168h",
        ...duration,
      },
      {
        key: "auth.absolute",
        label: "Maximum session lifetime",
        initial: "720h",
        ...duration,
      },
      {
        key: "auth.server_names",
        label: "Server names",
        initial: "",
        hint: "Comma-separated names for a generated certificate.",
      },
      {
        key: "auth.server_cert",
        label: "Server certificate",
        initial: "",
        hint: "Optional path to a PEM chain.",
      },
      {
        key: "auth.server_key",
        label: "Server key file",
        initial: "",
        hint: "Path only. Keep the private key on the server.",
      },
      {
        key: "auth.client_ca",
        label: "Additional client CA file",
        initial: "",
      },
      {
        key: "auth.ca_life",
        label: "CA lifetime",
        initial: "87600h",
        ...duration,
      },
      {
        key: "auth.server_life",
        label: "Server certificate lifetime",
        initial: "8760h",
        ...duration,
      },
      {
        key: "auth.client_life",
        label: "Client certificate lifetime",
        initial: "8760h",
        ...duration,
      },
    ],
  },
  {
    name: "AI proxy",
    icon: Bot,
    fields: [
      {
        key: "proxy.listen",
        label: "Proxy address",
        initial: "",
        hint: "Loopback IP and port. Leave blank for automatic selection.",
      },
      { key: "proxy.openai_url", label: "OpenAI upstream", initial: "" },
      { key: "proxy.anthropic_url", label: "Anthropic upstream", initial: "" },
      {
        key: "proxy.input_per_million",
        label: "USD per million input tokens",
        initial: "",
        hint: "Leave both rates empty for automatic pricing.",
        ...cost,
      },
      {
        key: "proxy.output_per_million",
        label: "USD per million output tokens",
        initial: "",
        hint: "Leave both rates empty for automatic pricing.",
        ...cost,
      },
      {
        key: "proxy.agent_budget",
        label: "Agent budget (USD)",
        initial: "0",
        hint: "Zero disables this limit.",
        ...cost,
      },
      {
        key: "proxy.iteration_budget",
        label: "Iteration budget (USD)",
        initial: "0",
        hint: "Zero disables this limit.",
        ...cost,
      },
      {
        key: "proxy.transcript_bodies",
        checkbox: true,
        label: "Store request and response bodies",
        initial: "true",
        hint: "May save prompts, code and secrets to disk. Turning this off keeps existing files.",
      },
    ],
  },
  {
    name: "Mail",
    icon: Mail,
    fields: [
      {
        key: "mail.max_queue_size",
        label: "Queue limit per agent",
        initial: "100",
        ...count,
      },
      {
        key: "mail.max_message_size",
        label: "Message size limit",
        initial: "32KiB",
        ...size,
      },
      {
        key: "mail.batch_size",
        label: "Messages per batch",
        initial: "10",
        ...count,
      },
      {
        key: "mail.max_batch_size",
        label: "Batch size limit",
        initial: "64KiB",
        ...size,
      },
      {
        key: "mail.page_size",
        label: "Messages per page",
        initial: "100",
        ...count,
      },
      {
        key: "mail.max_result_size",
        label: "Result size limit",
        initial: "768KiB",
        ...size,
      },
      {
        key: "mail.max_attempts",
        label: "Delivery attempts",
        initial: "5",
        ...count,
      },
      {
        key: "mail.retry_delay",
        label: "Retry delay",
        initial: "30s",
        ...duration,
      },
      {
        key: "mail.error_max_attempts",
        label: "Attempts after failure",
        initial: "20",
        ...count,
      },
      {
        key: "mail.error_retry_delay",
        label: "Initial delay after failure",
        initial: "1m",
        ...duration,
      },
      {
        key: "mail.error_retry_max_delay",
        label: "Maximum delay after failure",
        initial: "30m",
        ...duration,
      },
    ],
  },
  {
    name: "Logging",
    icon: FileClock,
    fields: [
      {
        key: "logging.level",
        label: "Recording level",
        initial: "info",
        options: levels,
        hint: "Minimum severity written to daemon.log.",
      },
      {
        key: "logging.rotation.max_size",
        label: "Maximum file size",
        initial: "20MB",
        ...size,
      },
      {
        key: "logging.rotation.max_files",
        label: "Files to keep",
        initial: "5",
        hint: "Includes the active file. Zero uses the default.",
        pattern: /^\d{1,3}$|^1000$/,
        error: "Enter a whole number from 0 to 1000.",
      },
      {
        key: "logging.rotation.max_age_days",
        label: "Retention (days)",
        initial: "14",
        ...days,
      },
      {
        key: "logging.console.enabled",
        label: "Console logging",
        initial: "false",
        checkbox: true,
        hint: "Write logs to the terminal when tariboyd runs in the foreground. Restart to apply.",
      },
      {
        key: "logging.console.output",
        label: "Console output",
        initial: "stderr",
        options: ["stderr", "stdout"],
      },
      {
        key: "logging.console.level",
        label: "Console log level",
        initial: "warn",
        options: levels,
      },
    ],
  },
  {
    name: "Tracing & export",
    icon: Activity,
    fields: [
      {
        key: "tracing.enabled",
        label: "Enable tracing",
        initial: "false",
        checkbox: true,
        hint: "Save OpenTelemetry spans and related logs as JSONL in logs/telemetry. Restart to apply.",
      },
      {
        key: "telemetry.local.log_level",
        label: "Local diagnostic log level",
        initial: "debug",
        options: levels,
        hint: "Set per-component levels in config.yaml on the server.",
      },
      {
        key: "telemetry.otlp.traces",
        label: "Export traces via OTLP",
        initial: "false",
        checkbox: true,
        hint: "Requires tracing. Configure the collector endpoint and optional token file in config.yaml on the server.",
      },
      {
        key: "telemetry.otlp.logs",
        label: "Export logs via OTLP",
        initial: "false",
        checkbox: true,
        hint: "Requires a collector endpoint on the server. Works even with tracing off.",
      },
      {
        key: "telemetry.otlp.log_level",
        label: "OTLP log level",
        initial: "info",
        options: levels,
      },
    ],
  },
  {
    name: "Operation retention",
    icon: Workflow,
    fields: [
      {
        key: "operations.retention.history_days",
        label: "History (days)",
        initial: "90",
        ...days,
      },
      {
        key: "operations.retention.logs_days",
        label: "Logs (days)",
        initial: "30",
        ...days,
      },
      {
        key: "operations.retention.logs_max_size",
        label: "Total log size limit",
        initial: "1GB",
        ...size,
      },
      {
        key: "operations.retention.operation_max_log_size",
        label: "Log limit per operation",
        initial: "50MB",
        ...size,
      },
    ],
  },
];
export const settings = sections.flatMap((s) => s.fields);
export const defaults: Values = Object.fromEntries(
  settings.map((f) => [f.key, f.initial]),
);

export function validate(values: Values) {
  const errors: Values = {};
  for (const field of settings) {
    if (
      field.pattern &&
      (values[field.key] || field.initial) &&
      !field.pattern.test(values[field.key])
    )
      errors[field.key] = field.error ?? "Check this value.";
  }
  if (values.mode === "local" && !/^127\.0\.0\.1:[1-9]\d*$/.test(values.listen))
    errors.listen = "Local mode requires 127.0.0.1 and a port.";
  if (values.mode === "secure" && !values.listen)
    errors.listen = "Enter the HTTPS listener address and port.";
  if (
    Boolean(values["auth.server_cert"]) !== Boolean(values["auth.server_key"])
  )
    errors["auth.server_key"] =
      "Provide both the certificate and the server key file.";
  if (
    values.mode === "secure" &&
    (!/^127\.0\.0\.1:[1-9]\d*$/.test(values.admin_listen) ||
      values.admin_listen.split(":")[1] === values.listen.split(":").at(-1))
  )
    errors.admin_listen = "Use a different port on 127.0.0.1.";
  if (values.mode === "legacy" && values.listen && !values.token_file)
    errors.token_file = "Choose a token file or clear the listen address.";
  return errors;
}

export function matches(query: string, ...text: (string | undefined)[]) {
  const target = text.join(" ").toLowerCase();
  return query
    .toLowerCase()
    .trim()
    .split(/\s+/)
    .every((word) => target.includes(word));
}

export function filterSections(query: string) {
  return sections
    .map((section) => ({
      ...section,
      fields: section.fields.filter((field) =>
        matches(query, section.name, field.key, field.label, field.hint),
      ),
    }))
    .filter((section) => section.fields.length);
}
