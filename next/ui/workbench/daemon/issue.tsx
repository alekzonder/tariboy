import { useState, type ReactNode } from "react";
import { Button, Disclosure, Failure } from "@tariboy/design-system";
import {
  CircleAlert,
  Copy,
  LockKeyhole,
  Plug,
  RefreshCw,
  Unplug,
} from "lucide-react";
import type { Issue } from "./state";
import "./issue.css";

export const issues = {
  read: [
    "Couldn’t read settings",
    "Check the configuration file on the host and try again.",
  ],
  connection: [
    "Couldn’t load daemon settings",
    "Check the connection and try again.",
  ],
  timeout: [
    "Couldn’t load daemon settings",
    "The request timed out. Check the connection and try again.",
  ],
  conflict: [
    "Settings changed on the server",
    "Refresh settings and review your edits against the latest values.",
  ],
  unknown: [
    "Couldn’t confirm the result",
    "Refresh settings to check the server before trying again.",
  ],
  save: [
    "Changes weren’t saved",
    "Check the values, access mode and file permissions on the host. Your edits are still here.",
  ],
  reload: [
    "Couldn’t reload configuration",
    "Check the configuration file on the host, then refresh settings.",
  ],
  restart: [
    "Couldn’t restart the daemon",
    "Check the installation and access settings on the host, then refresh settings.",
  ],
} as const;

export function SettingsIssue({
  title,
  message,
  icon: Icon = CircleAlert,
  page,
  children,
}: {
  title: string;
  message: string;
  icon?: typeof CircleAlert;
  page?: boolean;
  children?: ReactNode;
}) {
  const Heading = page ? "h1" : "h2";
  return (
    <div className={page ? "settings-issue blocking" : "settings-issue"}>
      <Failure>
        <Icon aria-hidden />
        <div>
          <Heading>{title}</Heading>
          <p>{message}</p>
        </div>
      </Failure>
      {children}
    </div>
  );
}

export function Unavailable({
  server,
  issue,
  compact,
  checking,
  retry,
  connection,
}: {
  server: string;
  issue: Issue;
  compact: boolean;
  checking: boolean;
  retry: () => Promise<unknown>;
  connection: () => void;
}) {
  const [feedback, report] = useState("");
  const denied = issue === "denied";
  const [title, message] = denied
    ? [
        "Operator access required",
        compact
          ? server + " requires operator access to view these settings."
          : "You’re connected to " +
            server +
            ". Ask the host administrator for operator access to manage daemon settings, view logs or restart the daemon.",
      ]
    : [issues[issue][0] + " on " + server, issues[issue][1]];
  const request =
    "Please review operator access to daemon settings on " +
    server +
    " for my connection (TARIBOY_SETTINGS_OPERATORS).";
  async function copy() {
    try {
      await navigator.clipboard.writeText(request);
      report("Request copied. Send it to your host administrator.");
    } catch {
      report("Copy this request manually. " + request);
    }
  }

  return (
    <SettingsIssue
      page={!compact}
      icon={denied ? LockKeyhole : Unplug}
      title={title}
      message={message}
    >
      <div className="daemon-actions">
        <Button
          variant={compact ? "outlined" : "action"}
          disabled={checking}
          onClick={async () => {
            report("");
            await retry();
            report(
              denied
                ? "Access is still restricted."
                : "Settings are still unavailable.",
            );
          }}
        >
          <RefreshCw aria-hidden />
          {checking
            ? denied
              ? "Checking…"
              : "Loading…"
            : denied
              ? "Check access"
              : "Try again"}
        </Button>
        {denied ? (
          <Button variant={compact ? "plain" : "outlined"} onClick={copy}>
            <Copy aria-hidden />
            Copy access request
          </Button>
        ) : (
          <Button variant="outlined" onClick={connection}>
            <Plug aria-hidden />
            Open connection
          </Button>
        )}
      </div>
      <div role="status">{checking ? "" : feedback}</div>
      {denied && !compact && (
        <Disclosure title="For host administrators">
          <p>
            Review <code>TARIBOY_SETTINGS_OPERATORS</code> in the daemon’s
            startup environment. The <code>local</code> value grants operator
            access to every local client.
          </p>
          <p>
            After changing the environment, restart the daemon on the host. Then
            check access here.
          </p>
        </Disclosure>
      )}
    </SettingsIssue>
  );
}
