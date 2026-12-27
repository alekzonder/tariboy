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
    return (
      <p className="daemon-info">
        {server} ·{" "}
        {state?.status === "connecting"
          ? "Connecting…"
          : "Open Connection to sign in or reconnect."}
      </p>
    );
  }
  if (state.status === "connected" && !compatible(state.apis.core, "1.12.0")) {
    return (
      <p className="daemon-info">
        {server} · Daemon settings require Core API 1.12 or later.
      </p>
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
  rpc,
  connected,
  server,
}: Props & { rpc: RpcClient; connected: boolean; server: string }) {
  const { model } = useWorkbench();
  const { sample } = useContext(SettingsStart);
  const { store, request, api } = settingsFor(rpc);
  const { snapshot, changes, dialog, notice, busy, error } = useStore(store);
  const logs = page === "core.logs";
  const service = page === "core.daemon";
  const config = !logs && !service;
  const show = (dialog: string) => store.setState({ dialog });
  const close = () => show("");
  const wasConnected = useRef(connected);
  useEffect(() => {
    const reconnect = connected && !wasConnected.current;
    wasConnected.current = connected;
    if (
      (!store.getState().snapshot || reconnect) &&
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
  const retry = () =>
    connected ? void request("read") : void model.reconnect(serverId);
  const failure = error && (
    <div role="alert" className="daemon-actions">
      {server} · {error}
      <Button onClick={retry}>Refresh settings</Button>
    </div>
  );
  if (!snapshot)
    return (
      failure || (
        <p className="daemon-info">
          {server} · {connected ? "Loading settings…" : "Disconnected"}
        </p>
      )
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
  const invalid = !!Object.keys(errors).length;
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
          ) : (
            <IconButton
              icon={RefreshCw}
              label="Refresh settings"
              disabled={!!busy || !connected || !!dirty.length}
              onClick={retry}
            />
          )}
        </div>
      )}
      {failure}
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
            tariboyd {snapshot.version} {connected && <>· PID {snapshot.pid}</>}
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
                  disabled={!!busy || !connected || !!dirty.length}
                  onClick={() => show("Reload config")}
                >
                  <RefreshCw aria-hidden />
                  Reload config
                </Button>
                <Button
                  variant="outlined"
                  disabled={!!busy || !connected || !!dirty.length}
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
          <Logs offline={!connected} api={api} />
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
              invalid ? (
                <span className="danger">
                  Fix errors in{" "}
                  {sections
                    .filter((s) => s.fields.some((f) => errors[f.key]))
                    .map((s) => s.name)
                    .join(", ")}
                  .
                </span>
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
                disabled={!dirty.length || invalid || !connected || !!busy}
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
              applies only the recording level ({saved[level]}). Other changes
              need a restart.
            </p>
          )}
          <div className="daemon-actions daemon-confirm">
            <Button variant="outlined" onClick={close}>
              Cancel
            </Button>
            <Button
              variant="action"
              danger={dialog === "Restart daemon"}
              disabled={!connected || !!busy}
              onClick={confirm}
            >
              {dialog === "Review changes" ? "Save changes" : dialog}
            </Button>
          </div>
        </Panel>
      )}
    </article>
  );
}
