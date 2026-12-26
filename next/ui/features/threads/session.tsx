import {
  useEffect,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
} from "react";
import { Pencil, Trash2 } from "lucide-react";
import {
  Button,
  Choice,
  Field,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  useConnection,
  Link,
  useApiAvailable,
  useMutation,
  useQuery,
} from "@tariboy/ui-sdk";
import type {
  CoreHarnessInspectResult,
  CoreThreadGetResult as Thread,
  CoreThreadUpdateParams,
} from "@tariboy/core-client";
import { harnessInspect, harnessList, threadUpdate, threadUnload } from "./api";
import type { NewThreadSettings } from "./new-thread-settings";
import { useWhileLoading } from "./loading";
import { ActionError } from "./permissions";

const labels: Record<string, string> = {
  default: "Default",
  "read-only": "Read only",
  ask: "Ask for approval",
  "accept-edits": "Allow edits",
  "auto-review": "Automatic review",
  deny: "Deny restricted actions",
  "full-access": "Full access",
};

function capitalize(value: string) {
  return value.charAt(0).toUpperCase() + value.slice(1);
}

export function harnessName(value: string) {
  if (value === "claude") return "Claude Code";
  if (value === "opencode") return "OpenCode";
  return capitalize(value);
}

type Params = {
  harness: string;
  model: string;
  effort: string;
  permission_mode: string;
};
type Control = ComponentProps<typeof Choice>;
type Controls = {
  params: Params;
  ready: boolean;
  harness: Control;
  model: Control;
  effort: Control;
  permissions: Control;
  feedback: ReactNode;
};
type SessionProps = {
  preferences?: NewThreadSettings;
  thread?: Thread;
  serverId: string;
  server: string;
  cwd: string;
  busy: boolean;
  children: (choices: Controls) => ReactNode;
};

export function SessionChoices({
  preferences,
  thread,
  serverId,
  server,
  cwd,
  busy,
  children,
}: SessionProps) {
  const { profileId } = useConnection(serverId);
  const list = useQuery(harnessList, {}, { serverId });
  const available = useApiAvailable({
    serverId,
    api: "core",
    version: harnessInspect.version,
  });
  const names = (list.data ?? [])
    .filter((h) => h.Installed && h.Modes?.includes("session"))
    .map((h) => h.Harness);
  const [values, edit] = useState<Partial<Params>>({});
  const selected = preferences?.lastHarness;
  const name =
    values.harness ??
    thread?.harness ??
    (selected && names.includes(selected) ? selected : (names[0] ?? ""));
  const saved = preferences?.harnesses[name];
  function change(
    field: "model" | "effort" | "permission_mode",
    value: string,
  ) {
    if (preferences) preferences.accept(name, field, value);
    else edit({ ...values, [field]: value });
  }
  const requested =
    saved?.permission_mode ??
    values.permission_mode ??
    (thread ? (thread.permission_mode ?? "") : "ask");
  const model = saved?.model ?? values.model ?? thread?.model ?? "";
  const effort = saved?.effort ?? values.effort ?? thread?.effort ?? "";
  const locked = !!thread?.run_id || !!thread?.request_id;
  // Editing a path can spawn a native process for every keystroke.
  const [typed, inspect] = useState(cwd);
  const directory = thread ? typed : cwd;
  useEffect(() => {
    if (cwd === directory) return;
    const timer = setTimeout(() => inspect(cwd), 220);
    return () => clearTimeout(timer);
  }, [cwd, directory]);

  function render(
    data?: CoreHarnessInspectResult,
    error?: Error | null,
    loading?: boolean,
  ) {
    const fields = data?.Fields ?? previous;
    const modes = fields?.permission_mode?.Values ?? [];
    const keep = !!thread && name === thread.harness && !requested;
    const valid =
      !loading &&
      !error &&
      data?.Installed &&
      data.Mode === "session" &&
      (!preferences || data.Harness === name);
    const permission =
      (valid && modes.includes(requested)) || locked ? requested : "";
    const enabled = !!valid && !busy && !list.stale && !inspection.stale;
    const ready = enabled && (!!permission || keep);
    function feedback() {
      if (locked) return null;
      if (list.error || error)
        return <ActionError server={server} error={list.error || error} />;
      if (list.isLoading) return null;
      if (!names.length)
        return (
          <ValidationMessage>
            No session harness is installed on this server.
          </ValidationMessage>
        );
      if (!names.includes(name))
        return (
          <ValidationMessage>
            {harnessName(name)} is unavailable on this server.
          </ValidationMessage>
        );
      if (!cwd && !thread) return null;
      if (!cwd.startsWith("/"))
        return (
          <ValidationMessage>
            Enter an absolute path on this server.
          </ValidationMessage>
        );
      if (cwd !== directory || loading) return null;
      if (!valid || (!modes.length && !keep))
        return (
          <ValidationMessage>
            {data?.Notice || "No session settings are available."}
          </ValidationMessage>
        );
      if (!permission && !keep)
        return (
          <ValidationMessage>
            Choose a permission mode supported by {harnessName(name)}.
          </ValidationMessage>
        );
      return data?.Notice && <small>{data.Notice}</small>;
    }

    function custom(key: "model" | "effort", value: string): Control {
      const field = fields?.[key];
      const format = key === "effort" ? capitalize : (v: string) => v;
      const fallback =
        thread || field?.Default === "native" ? "" : (field?.Default ?? "");
      const correctModel = !busy && !!error && key === "model" && !!value;
      return {
        label: capitalize(key),
        value,
        custom: true,
        busy: key === "model" && loading && !!previous,
        placeholder: list.isLoading || (!!loading && !previous),
        disabled:
          (!enabled && !correctModel) || field?.Support === "unsupported",
        options: [
          {
            value: "",
            label:
              format(fallback) ||
              (thread ? "Harness default" : capitalize(key)),
          },
          ...(field?.Values ?? [])
            .filter((item) => item && item !== fallback)
            .map((value) => ({ value, label: format(value) })),
        ],
        change: (choice) => change(key, choice.trim()),
      };
    }
    return children({
      params: { harness: name, model, effort, permission_mode: permission },
      ready,
      feedback: feedback(),
      harness: {
        label: "Harness",
        placeholder: list.isLoading,
        value: name,
        options: names.map((value) => ({ value, label: harnessName(value) })),
        disabled: busy || locked || !!thread?.session_id || !names.length,
        change: (harness) => {
          if (preferences) preferences.accept(harness);
          else if (harness !== name)
            edit({ harness, model: "", effort: "", permission_mode: "ask" });
        },
      },
      model: custom("model", model),
      effort: custom("effort", effort),
      permissions: {
        label: "Permissions",
        placeholder: list.isLoading || (!!loading && !previous),
        value: loading && modes.includes(requested) ? requested : permission,
        options: [
          ...(!permission
            ? [
                {
                  value: "",
                  label: keep ? "Keep current policy" : "Choose permissions",
                },
              ]
            : []),
          ...(locked && permission ? [permission] : modes).map((value) => ({
            value,
            label: labels[value] ?? value,
          })),
        ],
        disabled: !enabled || !modes.length,
        change: (permission_mode) => change("permission_mode", permission_mode),
      },
    });
  }
  const enabled =
    !locked &&
    available &&
    !list.error &&
    !list.isLoading &&
    names.includes(name) &&
    cwd.startsWith("/") &&
    cwd === directory;
  const inspection = useQuery(
    harnessInspect,
    { cwd, name, model, mode: "session" },
    { serverId: enabled ? serverId : "" },
  );
  const previous = useWhileLoading(
    JSON.stringify([serverId, profileId, cwd, name]),
    enabled ? inspection.data?.Fields : undefined,
    enabled && inspection.isLoading,
  );
  return enabled
    ? render(inspection.data, inspection.error, inspection.isLoading)
    : render();
}

export function SessionSettings({
  stale = false,
  thread,
  serverId,
  server,
  close,
}: {
  stale?: boolean;
  thread: Thread;
  serverId: string;
  server: string;
  close: () => void;
}) {
  const { id } = thread;
  const update = useMutation(threadUpdate, { serverId, strategy: "confirmed" });
  const unload = useMutation(threadUnload, { serverId });
  const [directory, setCwd] = useState<string>();
  const root = useRef<HTMLDivElement>(null);
  const cwd = thread.session_id ? thread.cwd : (directory ?? thread.cwd);
  const loaded = !!thread.run_id || !!thread.request_id;
  const busy = stale || unload.isPending || update.isPending;
  const error = unload.error || update.error;
  return (
    <div className="studio-session" ref={root}>
      <div className="line">
        <strong>
          {thread.title || thread.native_title || "Thread #" + id}
        </strong>
        <Link
          screen="core.threadAction"
          serverId={serverId}
          params={{ id, action: "rename" }}
        >
          <Pencil />
          Rename
        </Link>
      </div>
      <div className="studio-path">
        {server} · {thread.cwd}
      </div>
      {!thread.session_id && (
        <Field label="Directory" stacked>
          <TextInput
            value={cwd}
            disabled={loaded || busy}
            onChange={(e) => setCwd(e.target.value)}
          />
        </Field>
      )}
      <SessionChoices {...{ thread, serverId, server, cwd, busy }}>
        {({ params, ready, harness, model, effort, permissions, feedback }) => {
          const patch: CoreThreadUpdateParams = { id };
          if (!thread.session_id && cwd !== thread.cwd) patch.cwd = cwd;
          for (const key of [
            "harness",
            "model",
            "effort",
            "permission_mode",
          ] as const) {
            if (params[key] !== (thread[key] ?? "")) patch[key] = params[key];
          }
          return (
            <>
              <div className="studio-grid">
                {[harness, model, effort, permissions].map((field) => (
                  <div key={field.label} className="studio-field">
                    {field.label}
                    <Choice {...field} />
                  </div>
                ))}
              </div>
              {feedback}
              {loaded && (
                <p>
                  {thread.request_id
                    ? "Wait for the current turn to finish before changing settings."
                    : "Unload the session to edit settings. Your conversation and draft will stay here."}
                </p>
              )}
              {error && <ActionError server={server} error={error} />}
              <div className="line">
                <Link
                  className="danger"
                  screen="core.threadAction"
                  serverId={serverId}
                  params={{ id, action: "delete" }}
                >
                  <Trash2 />
                  Delete thread
                </Link>
                {loaded ? (
                  <Button
                    variant="outlined"
                    busy={unload.isPending}
                    disabled={busy || !!thread.request_id}
                    onClick={() => void unload.mutate({ id }).catch(() => {})}
                  >
                    Unload session
                  </Button>
                ) : (
                  <Button
                    variant="action"
                    busy={update.isPending}
                    disabled={!ready || Object.keys(patch).length === 1}
                    onClick={() =>
                      void update.mutate(patch).then(
                        () => {
                          if (root.current) close();
                        },
                        () => {},
                      )
                    }
                  >
                    Save changes
                  </Button>
                )}
              </div>
            </>
          );
        }}
      </SessionChoices>
    </div>
  );
}
