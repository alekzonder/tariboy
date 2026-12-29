import { serverName } from "@tariboy/ui-sdk";
import { useWorkbench } from "../../runtime/provider";
import { useContext, createContext, useEffect, useRef } from "react";
import {
  Button,
  IconButton,
  Panel,
  Select,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  Check,
  ArrowUpRight,
  FileText,
  RefreshCw,
  RotateCcw,
} from "lucide-react";
import { defaults, sections, settings, validate } from "./config";
import { issues, SettingsIssue, Unavailable } from "./issue";
import { Logs } from "./logs";
import "./daemon.css";
import { useStore } from "zustand";
import { compatible, type RpcClient } from "@tariboy/client";
import { settingsFor, values } from "./state";

export const SettingsStart = createContext<{
  page?: string;
  query?: string;
  all?: boolean;
  sample?: boolean;
}>({});
const level = "logging.level";
const tls = "Sessions & TLS";
type Props = {
  id: string;
  workspace: string;
  page?: string;
  results?: typeof sections;
  global?: boolean;
  connection: () => void;
  jump: (name: string, field?: string, id?: string) => void;
};

export function Daemon(props: Props) {
  const { model } = useWorkbench();
  const { connections } = model;
  const { id } = props;
  const server = serverName(model.store.getState().servers, id);
  const profile = connections.localProfile(id);
  const state = connections.states.getState()[id];
  if (
    !profile ||
    !state?.profileId ||
    (!profile.identity && profile.transport)
  ) {
    if (state?.status === "connecting")
      return (
        <p className="daemon-info" role="status">
          Connecting to {server}…
        </p>
      );
    return (
      <SettingsIssue
        page={!props.results}
        title={"Connect to " + server}
        message="Sign in or reconnect to view daemon settings."
      >
        <div className="daemon-actions">
          <Button variant="outlined" onClick={props.connection}>
            Open connection
          </Button>
        </div>
      </SettingsIssue>
    );
  }
  if (state.status === "connected" && !compatible(state.apis.core, "1.12.0")) {
    return (
      <SettingsIssue
        page={!props.results}
        title={"Update " + server}
        message="Daemon settings require Core API 1.12 or later. Ask the host administrator to update the daemon."
      />
    );
  }
  return (
    <Editor
      {...props}
      key={profile.id}
      rpc={profile.rpc}
      connected={state.status === "connected"}
      server={server}
    />
  );
}

function Editor({
  id: serverId,
  workspace,
  page,
  results,
  global,
  jump,
  connection,
  rpc,
  connected,
  server,
}: Props & { rpc: RpcClient; connected: boolean; server: string }) {
  const { model } = useWorkbench();
  const { sample } = useContext(SettingsStart);
  const { store, request, api, deny } = settingsFor(rpc);
  const { snapshot, changes, dialog, notice, busy, error } = useStore(store);
  const logs = page === "core.logs";
  const service = page === "core.daemon";
  const config = !logs && !service;
  const show = (dialog: string) => store.setState({ dialog });
  const close = () => {
    if (!busy)
      store.setState({
        dialog: undefined,
        error: error === "save" ? undefined : error,
      });
  };
  const wasConnected = useRef(connected);
  useEffect(() => {
    const reconnect = connected && !wasConnected.current;
    wasConnected.current = connected;
    if (
      ((!store.getState().snapshot && !store.getState().error) || reconnect) &&
      connected &&
      !Object.keys(store.getState().changes).length &&
      !store.getState().busy
    )
      void request("read");
  }, [connected, request, store]);
  useEffect(() => {
    if (!connected || busy !== "restart") return;
    const timeout = setTimeout(() => void request("read"), 1200);
    return () => clearTimeout(timeout);
  }, [busy, connected, request]);
  const retry = () => (connected ? request("read") : model.reconnect(serverId));
  const failureRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (error && !results)
      failureRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [error, results]);
  if (!snapshot) {
    if (connected && !error)
      return (
        <p role="status" className="daemon-info">
          Loading settings for {server}…
        </p>
      );
    const issue = connected && error ? error : "connection";
    return (
      <Unavailable
        key={issue}
        issue={issue}
        server={server}
        compact={!!results}
        checking={!!busy}
        retry={retry}
        connection={connection}
      />
    );
  }
  const failedSave = error === "save";
  const refreshRequired = !!error && !failedSave;
  const failure = error && error !== "denied" && (
    <SettingsIssue title={issues[error][0]} message={issues[error][1]}>
      {refreshRequired && (
        <div className="daemon-actions">
          <Button variant="outlined" disabled={!!busy} onClick={retry}>
            {connected ? "Refresh settings" : "Reconnect"}
          </Button>
        </div>
      )}
    </SettingsIssue>
  );
  const running = values(snapshot.running);
  const next = values(snapshot.next);
  const saved = { ...next, ...snapshot.file };
  if (!saved.mode) saved.mode = "legacy";
  const draft = { ...saved, ...changes };
  for (const field of settings) {
    const mode = field.key.startsWith("auth.") ? "secure" : field.mode;
    if (mode && mode !== draft.mode) draft[field.key] = defaults[field.key];
  }
  const dirty = settings.filter((f) => draft[f.key] !== saved[f.key]);
  const waiting = settings.filter((f) => next[f.key] !== running[f.key]);
  const errors = validate(draft);
  const firstError = sections.find((s) => s.fields.some((f) => errors[f.key]));
  const status =
    busy === "restart" ? "Restarting" : connected ? "Running" : "Disconnected";
  const message = waiting.some((f) => f.key !== level)
    ? "Restart to apply saved changes."
    : waiting.length
      ? "Reload to apply the recording level."
      : notice;
  function change(key: string, value: string) {
    const update = { ...changes, [key]: value };
    if (value === saved[key]) delete update[key];
    store.setState({ changes: update, notice: undefined });
  }
  function confirm() {
    if (dialog === "Review changes") {
      const patch = Object.fromEntries(
        dirty.map(({ key }) => [
          key,
          key === "mode" && draft[key] === "legacy" ? "" : draft[key],
        ]),
      );
      if (draft.mode !== "secure" && dirty.some((f) => f.key === "mode")) {
        for (const key of Object.keys(snapshot!.file ?? {}))
          if (key.startsWith("auth.") || key === "admin_listen")
            patch[key] = "";
      }
      void request("save", patch);
    } else void request(dialog === "Reload config" ? "reload" : "restart");
  }
  return (
    <article className="daemon-body" aria-label={server}>
      {(!results || global) && (
        <div className="daemon-bar">
          <div>
            <div className="daemon-actions">
              <h1>{server}</h1>
              <span
                role="status"
                className={connected ? "daemon-running" : "danger"}
              >
                {status}
              </span>
            </div>
            <p>
              {workspace} / {running.listen || "Unix socket"}
            </p>
          </div>
          {sample ? (
            <span className="daemon-sample">Mock data</span>
          ) : refreshRequired ? null : (
            <IconButton
              icon={RefreshCw}
              label="Refresh settings"
              disabled={!!busy || !connected || !!dirty.length}
              onClick={retry}
            />
          )}
        </div>
      )}
      {failure && !dialog && <div ref={failureRef}>{failure}</div>}
      {(!connected || busy === "restart") && (
        <p role="status" className="daemon-info">
          {status === "Restarting"
            ? "Waiting for " + server + " to reconnect…"
            : "Showing the last snapshot. Reconnect in Daemon before saving changes."}
        </p>
      )}
      {service && (
        <div className="daemon-content">
          <h2>Daemon</h2>
          <p>
            tariboyd {snapshot.version}
            {snapshot.build && (
              <span
                title={[
                  snapshot.build.revision,
                  snapshot.build.commit_time,
                ].join(" ")}
              >
                {" · "}
                {snapshot.build.channel}{" "}
                {/^[a-f0-9]{40}$/.test(snapshot.build.revision) && (
                  <a
                    href={`https://github.com/alekzonder/tariboy/commit/${snapshot.build.revision}`}
                    target="_blank"
                    rel="noreferrer"
                  >
                    {snapshot.build.revision.slice(0, 8)}
                  </a>
                )}
                {snapshot.build.dirty && "-dirty"}
              </span>
            )}{" "}
            {connected && <>· PID {snapshot.pid}</>}
          </p>
          <p>
            Reload applies the saved recording level without disconnecting
            clients. Restart applies all saved changes and briefly disconnects
            clients.
          </p>
          {dirty.length > 0 && (
            <p>Review or discard your unsaved changes first.</p>
          )}
          <div className="daemon-actions">
            {status === "Disconnected" ? (
              <Button variant="outlined" onClick={retry}>
                <RefreshCw aria-hidden />
                Reconnect
              </Button>
            ) : (
              <>
                <Button
                  variant="outlined"
                  disabled={
                    !!busy || !connected || !!dirty.length || refreshRequired
                  }
                  onClick={() => show("Reload config")}
                >
                  <RefreshCw aria-hidden />
                  Reload config
                </Button>
                <Button
                  variant="outlined"
                  disabled={
                    !!busy || !connected || !!dirty.length || refreshRequired
                  }
                  onClick={() => show("Restart daemon")}
                >
                  <RotateCcw aria-hidden />
                  Restart
                </Button>
              </>
            )}
          </div>
        </div>
      )}
      {logs && (
        <div className="daemon-content">
          <h2>Daemon logs</h2>
          <Logs offline={!connected} api={api} deny={deny} />
        </div>
      )}
      {config && (
        <div className="daemon-content">
          {(results ?? sections).map(({ name, fields }) => {
            const locked = name === tls && draft.mode !== "secure";
            return (
              <section
                key={name}
                data-section={name}
                id={results ? undefined : "section-" + name}
              >
                <h2>{name}</h2>
                {locked && (
                  <div className="daemon-actions">
                    These settings require secure access.
                    <Button
                      variant="outlined"
                      onClick={() => jump("Network", "mode", serverId)}
                    >
                      Open Network
                    </Button>
                  </div>
                )}
                {fields
                  .filter((f) => results || !f.mode || f.mode === draft.mode)
                  .map(({ key, label, hint, options, mode }) => {
                    const id = serverId + "-" + key;
                    const canEdit = !locked && (!mode || mode === draft.mode);
                    const props = {
                      id,
                      value: draft[key],
                      disabled: !canEdit || !!busy,
                      "aria-describedby":
                        id + "-hint" + (errors[key] ? " " + id + "-error" : ""),
                      "aria-invalid": !!errors[key],
                      onChange: (e: { target: { value: string } }) =>
                        change(key, e.target.value),
                    };
                    return (
                      <div className="daemon-row" key={key} tabIndex={-1}>
                        <div>
                          <label htmlFor={id}>{label}</label>
                          {results && (
                            <IconButton
                              icon={ArrowUpRight}
                              label={"Show " + label + " in " + name}
                              onClick={() =>
                                jump(
                                  name,
                                  !canEdit && mode ? "mode" : key,
                                  serverId,
                                )
                              }
                            />
                          )}
                          <p id={id + "-hint"}>
                            {!canEdit && mode
                              ? "Requires " + mode + " access. "
                              : null}
                            {hint || key}
                          </p>
                          {results && hint && <code>{key}</code>}
                        </div>
                        <div>
                          {options ? (
                            <Select {...props} options={options} />
                          ) : key === "proxy.transcript_bodies" ? (
                            <input
                              type="checkbox"
                              id={id}
                              aria-describedby={id + "-hint"}
                              disabled={props.disabled}
                              checked={draft[key] === "true"}
                              onChange={(e) =>
                                change(key, String(e.target.checked))
                              }
                            />
                          ) : (
                            <TextInput {...props} placeholder="Not set" />
                          )}
                          {errors[key] && (
                            <ValidationMessage id={id + "-error"}>
                              {errors[key]}
                            </ValidationMessage>
                          )}
                          {draft[key] !== running[key] && (
                            <p>In use: {running[key] || "Not set"}</p>
                          )}
                          {snapshot.file?.[key] !== undefined &&
                            next[key] !== saved[key] && (
                              <p>After restart: {next[key] || "Not set"}</p>
                            )}
                        </div>
                      </div>
                    );
                  })}
              </section>
            );
          })}
        </div>
      )}
      {(!global || !!dirty.length || !!message) && (
        <div className="daemon-footer">
          <div className="daemon-actions" role="status">
            {global && <strong>{server}</strong>}
            {dirty.length ? (
              firstError ? (
                <Button
                  className="danger"
                  onClick={() =>
                    jump(
                      firstError.name,
                      firstError.fields.find((f) => errors[f.key])?.key,
                      serverId,
                    )
                  }
                >
                  <ArrowUpRight aria-hidden />
                  Fix errors in {firstError.name}
                </Button>
              ) : (
                dirty.length +
                " unsaved " +
                (dirty.length === 1 ? "change" : "changes")
              )
            ) : message ? (
              <>
                <Check aria-hidden />
                {message}
              </>
            ) : (
              <>
                <FileText aria-hidden />
                {logs ? "logs/daemon.log" : snapshot.path}
              </>
            )}
          </div>
          {config || dirty.length ? (
            <div className="daemon-actions">
              {dirty.length > 0 && (
                <Button
                  variant="outlined"
                  disabled={!!busy}
                  onClick={() => store.setState({ changes: {} })}
                >
                  Discard
                </Button>
              )}
              <Button
                variant="action"
                disabled={
                  !dirty.length ||
                  !!firstError ||
                  !connected ||
                  !!busy ||
                  refreshRequired
                }
                onClick={() => show("Review changes")}
              >
                Review changes
              </Button>
            </div>
          ) : null}
        </div>
      )}
      {dialog && (
        <Panel
          title={
            dialog === "Review changes"
              ? dialog
              : dialog + " on " + server + "?"
          }
          close={close}
        >
          {dialog === "Review changes" ? (
            <>
              <p>
                Save to {snapshot.path} on {server}. The running daemon will
                keep its current settings.
              </p>
              {failure}
              <dl>
                {dirty.map((f) => (
                  <div key={f.key}>
                    <dt>{f.label}</dt>
                    <dd>
                      {saved[f.key] || "Not set"} → {draft[f.key] || "Not set"}
                    </dd>
                  </div>
                ))}
              </dl>
              {dirty.some(
                (f) =>
                  f.key === "listen" ||
                  f.key === "mode" ||
                  f.key === "base_dir",
              ) && (
                <p>
                  Check that you can reconnect to this installation before
                  restarting.
                </p>
              )}
              {draft.mode !== "secure" && saved.mode === "secure" && (
                <p>
                  Leaving secure mode removes authentication settings from the
                  file.
                </p>
              )}
              <p>
                Launch flags and environment variables take precedence over the
                file.
              </p>
            </>
          ) : dialog === "Restart daemon" ? (
            <p>
              Clients will disconnect. Background operations and proxy requests
              may be interrupted. Active agents can keep running. The daemon
              will use the saved configuration.
            </p>
          ) : (
            <p>
              Read config.yaml again without disconnecting clients. Reload
              applies only the recording level ({next[level]}). Other changes
              need a restart.
            </p>
          )}
          <div className="daemon-actions daemon-confirm">
            <Button variant="outlined" disabled={!!busy} onClick={close}>
              {failedSave ? "Back to editing" : "Cancel"}
            </Button>
            <Button
              variant="action"
              danger={dialog === "Restart daemon"}
              disabled={!connected || !!busy}
              onClick={confirm}
            >
              {busy === "save"
                ? "Saving…"
                : failedSave
                  ? "Try saving again"
                  : dialog === "Review changes"
                    ? "Save changes"
                    : dialog}
            </Button>
          </div>
        </Panel>
      )}
    </article>
  );
}
