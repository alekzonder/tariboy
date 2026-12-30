import { useRef, useState, useContext } from "react";
import { SettingsStart } from "./daemon";
import { Button, IconButton, Panel } from "@tariboy/design-system";
import { Check, FileText, RefreshCw } from "lucide-react";
import { matches } from "./config";
import { SettingRow } from "./row";
import { issues, SettingsIssue } from "./issue";
import type { Module, ModuleStore } from "./module-state";

export function moduleTitle(name: string) {
  return name === "ui"
    ? "UI Host"
    : name.charAt(0).toUpperCase() + name.slice(1);
}
function label(field: NonNullable<Module["fields"]>[number]) {
  if (field.label) return field.label;
  const text = field.key.replace(/[._-]/g, " ");
  return text.charAt(0).toUpperCase() + text.slice(1);
}
export function moduleMatches(module: Module, query: string) {
  return (module.fields ?? []).filter((f) =>
    matches(
      query,
      "Modules",
      moduleTitle(module.name),
      f.key,
      label(f),
      f.hint,
    ),
  );
}

export function Modules({
  source,
  server,
  workspace,
  address,
  id,
  connected,
  query = "",
  global,
  name,
  jump,
  serverHeading,
}: {
  source?: ModuleStore;
  server: string;
  workspace: string;
  address?: string;
  id: string;
  connected: boolean;
  query?: string;
  global?: boolean;
  name?: string;
  jump: (name: string, field?: string, id?: string) => void;
  serverHeading: boolean;
}) {
  const { sample } = useContext(SettingsStart);
  const snapshot = source?.store.getState().snapshot;
  const modules = snapshot?.modules?.filter((m) =>
    name ? m.name === name : moduleMatches(m, query).length,
  );
  const issue = source?.store.getState().issue;
  const refresh = () => source?.request("read");
  if (!source || !snapshot) {
    if (query && (!source || issue === "denied")) return null;
    if (!source || !connected)
      return (
        <p className="daemon-info">
          Connect to {server} with Core API 1.18 or later to view module
          settings.
        </p>
      );
    if (issue)
      return (
        <SettingsIssue
          title={"Module settings unavailable on " + server}
          message={
            issue === "denied"
              ? "Ask the host administrator for operator access."
              : "Check the connection and try again."
          }
        >
          <Button variant="outlined" onClick={refresh}>
            Refresh module settings
          </Button>
        </SettingsIssue>
      );
    return (
      <p className="daemon-info" role="status">
        Loading module settings for {server}…
      </p>
    );
  }
  if (!modules?.length)
    return name ? (
      <p className="daemon-info">
        This module has no available settings on {server}.
      </p>
    ) : null;
  const state = source.store.getState();
  return (
    <article className="daemon-body" aria-label={server + " module settings"}>
      {serverHeading && (
        <div className="daemon-bar">
          <div>
            <div className="daemon-actions">
              <h1>{server}</h1>
              <span
                className={
                  !connected
                    ? "danger"
                    : name && !modules[0].enabled
                      ? "daemon-sample"
                      : "daemon-running"
                }
              >
                {!connected
                  ? "Disconnected"
                  : name && !modules[0].enabled
                    ? "Disabled"
                    : "Connected"}
              </span>
            </div>
            <p>
              {workspace} / {address || server}
            </p>
          </div>
          {sample ? (
            <span className="daemon-sample">Mock data</span>
          ) : (
            !issue && (
              <IconButton
                icon={RefreshCw}
                label="Refresh module settings"
                disabled={!connected || !!state.busy}
                onClick={refresh}
              />
            )
          )}
        </div>
      )}
      {issue && (
        <SettingsIssue
          title={"Module settings · " + server}
          message={
            issue === "restart"
              ? "Module restart failed. The saved settings remain on disk."
              : issue === "save"
                ? "Changes were not saved. Check the values and try again."
                : issue === "denied"
                  ? "Operator access required."
                  : issues[issue][1]
          }
        >
          <Button
            variant="outlined"
            disabled={!connected || !!state.busy}
            onClick={refresh}
          >
            Refresh module settings
          </Button>
        </SettingsIssue>
      )}
      {modules.map((m) => (
        <ModuleEditor
          key={m.name}
          module={m}
          source={source}
          id={id}
          server={server}
          global={global}
          query={query}
          disabled={
            !connected ||
            !!state.busy ||
            (!!issue && issue !== "save" && issue !== "restart")
          }
          jump={jump}
        />
      ))}
    </article>
  );
}
const restriction = "sources.restrict_directory";
const warning =
  "Other accessible folders are allowed. Writable sources can change files there.";
function ModuleEditor({
  module,
  source,
  id,
  server,
  query,
  global,
  disabled,
  jump,
}: {
  module: Module;
  source: ModuleStore;
  id: string;
  server: string;
  query: string;
  global?: boolean;
  disabled: boolean;
  jump: (name: string, field?: string, id?: string) => void;
}) {
  const [review, open] = useState(false);
  const action = useRef<HTMLDivElement>(null);
  const { name, enabled } = module;
  const title = moduleTitle(name);
  const path = "modules/" + name + "/data/config.yaml";
  const { edits, busy } = source.store.getState();
  const edit = edits.get(name);
  const changes = edit?.changes ?? {};
  const dirty = (module.fields ?? []).filter((f) =>
    Object.hasOwn(changes, f.key),
  );
  const pending = edit?.pending;
  const display = (key: string, value: string) =>
    name === "library" && key === restriction
      ? value === "true"
        ? "Library folder only"
        : "Other folders allowed"
      : value || "Not set";
  function change(key: string, value: string) {
    const next = { ...changes, [key]: value };
    if (module.fields?.find((f) => f.key === key)?.value === value)
      delete next[key];
    source.edit(name, { changes: next, notice: undefined });
  }
  function close() {
    open(false);
    requestAnimationFrame(() =>
      action.current
        ?.querySelector<HTMLButtonElement>("button.action")
        ?.focus(),
    );
  }
  const activation = enabled
    ? "Restart " + title + " to apply changes."
    : "Changes apply when the module is enabled.";
  if (module.unavailable)
    return (
      <SettingsIssue
        title={title + " settings unavailable"}
        message="Check the module configuration and schema on the host."
      />
    );
  return (
    <>
      <div className="daemon-content">
        <section data-section={name}>
          <h2>{title}</h2>
          {moduleMatches(module, query).map((f) => {
            const value = Object.hasOwn(changes, f.key)
              ? changes[f.key]
              : f.value;
            const hint =
              name === "library" && f.key === restriction && value === "false"
                ? warning
                : f.hint;
            return (
              <SettingRow
                key={f.key}
                id={id + "-" + name + "-" + f.key}
                name={title}
                field={{
                  key: f.key,
                  label: label(f),
                  hint,
                  initial: f.value,
                  checkbox: f.type === "boolean",
                  options:
                    name === "ui" &&
                    f.key === "default_server.mode" &&
                    ["local", "secure"].includes(f.value)
                      ? ["local", "secure"]
                      : undefined,
                }}
                value={value}
                saved={f.value}
                disabled={disabled}
                change={change}
                showKey
                jump={query ? () => jump(name, f.key, id) : undefined}
              />
            );
          })}
        </section>
      </div>
      {(!global || dirty.length > 0 || pending || edit?.notice) && (
        <div className="daemon-footer">
          <div className="daemon-actions" role="status">
            {global && (
              <strong>
                {server} / {title}
              </strong>
            )}
            {dirty.length ? (
              dirty.length +
              " unsaved " +
              (dirty.length === 1 ? "change" : "changes")
            ) : pending || edit?.notice ? (
              <>
                <Check aria-hidden />
                {pending
                  ? "Restart " + title + " to apply saved changes."
                  : edit?.notice}
              </>
            ) : (
              <>
                <FileText aria-hidden />
                <span>
                  {path} · {activation}
                </span>
              </>
            )}
          </div>
          <div className="daemon-actions" ref={action}>
            {!!dirty.length && (
              <Button
                variant="outlined"
                disabled={!!busy}
                onClick={() => source.edit(name, { changes: {} })}
              >
                Discard
              </Button>
            )}
            {pending && !dirty.length ? (
              <Button
                variant="action"
                disabled={disabled}
                onClick={() => source.request("restart", module)}
              >
                {busy === "restart" ? "Restarting…" : "Restart " + title}
              </Button>
            ) : (
              <Button
                variant="action"
                disabled={disabled || !dirty.length}
                onClick={() => open(true)}
              >
                Review changes
              </Button>
            )}
          </div>
        </div>
      )}
      {review && (
        <Panel
          title="Review changes"
          close={() => {
            if (!busy) close();
          }}
        >
          <p>
            Save to {path} on {server}. {activation}
          </p>
          <dl>
            {dirty.map((f) => (
              <div key={f.key}>
                <dt>{label(f)}</dt>
                <dd>
                  {display(f.key, f.value)} → {display(f.key, changes[f.key])}
                </dd>
              </div>
            ))}
          </dl>
          {name === "library" && changes[restriction] === "false" && (
            <p>{warning}</p>
          )}
          <div className="daemon-actions daemon-confirm">
            <Button variant="outlined" disabled={!!busy} onClick={close}>
              Cancel
            </Button>
            <Button
              variant="action"
              disabled={disabled || !dirty.length}
              onClick={async () => {
                await source.request("save", module);
                close();
              }}
            >
              {busy === "save" ? "Saving…" : "Save changes"}
            </Button>
          </div>
        </Panel>
      )}
    </>
  );
}
