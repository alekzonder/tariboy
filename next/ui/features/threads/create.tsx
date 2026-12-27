import {
  useEnvironment,
  type EnvironmentControls,
} from "./library/environment";
import {
  useImperativeHandle,
  type Ref,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import type {
  CoreThreadCreateParams,
  CoreThreadGetResult,
} from "@tariboy/core-client";
import {
  Skeleton,
  Spinner,
  Button,
  Combobox,
  EmptyState,
  Field,
  FormFooter,
  Select,
  Session,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  useApiAvailable,
  useWhileLoading,
  useConnection,
  useMutation,
  useNavigation,
  usePreference,
  useQuery,
  useServers,
} from "@tariboy/ui-sdk";
import {
  useNewThreadSettings,
  type NewThreadSettings,
} from "./new-thread-settings";
import { needsModel, settingProblem } from "./session";
import { ActionError } from "./permissions";
import { harnessInspect, harnessList, serverName, threadCreate } from "./api";

const labels: Record<string, string> = {
  default: "Default",
  "read-only": "Read only",
  ask: "Ask for approval",
  "accept-edits": "Allow edits",
  "auto-review": "Automatic review",
  deny: "Deny restricted actions",
  "full-access": "Full access",
};

export function CreateThread() {
  const servers = useServers();
  const [selected, select] = useState<string>();
  const serverId =
    servers.find((server) => server.id === selected)?.id ?? servers[0]?.id;
  if (selected && selected !== serverId) select(undefined);
  if (!serverId)
    return (
      <Session empty>
        <EmptyState title="New thread">
          Add a server in Workspace settings to start a conversation.
        </EmptyState>
      </Session>
    );
  return (
    <div
      className="column thread-page"
      style={{
        maxWidth: 560,
        overflowWrap: "anywhere",
      }}
    >
      <h1 style={{ paddingInline: "var(--tb-space-4)" }}>New thread</h1>
      <Registration
        key={serverId}
        serverId={serverId}
        select={select}
        focusServer={!!selected}
      />
    </div>
  );
}

function Registration({
  focusServer,
  serverId,
  select,
}: {
  serverId: string;
  select: (id: string) => void;
  focusServer: boolean;
}) {
  const servers = useServers();
  const available = useServers({ api: "core", version: threadCreate.version });
  const preferences = useNewThreadSettings(serverId);
  const { profileId } = useConnection(serverId);
  const { open } = useNavigation();
  const [recent, save] = usePreference<string[]>("recentDirectories", [], {
    scope: "server",
    serverId,
  });
  const { mutate, isPending } = useMutation(threadCreate, {
    serverId,
    strategy: "pending",
  });
  const [error, setError] = useState<Error>();
  const busy = useRef(false);
  const resources = useRef<EnvironmentControls>(null);
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (
      !available.some((server) => server.id === serverId) ||
      busy.current ||
      isPending ||
      !form.reportValidity()
    )
      return;
    const data = new FormData(form);
    const read = (key: string) => String(data.get(key) ?? "");
    const cwd = read("cwd"),
      harness = read("harness"),
      permission_mode = read("permission_mode");
    if (!cwd.startsWith("/") || !harness || !permission_mode) return;
    const params: CoreThreadCreateParams = { cwd, harness, permission_mode };
    for (const field of ["title", "model", "effort"] as const) {
      const value = read(field).trim();
      if (value) params[field] = value;
    }
    resources.current?.prepare(async (environment) => {
      if (environment) params.environment = environment;
      busy.current = true;
      setError(undefined);
      try {
        const { id } = await mutate(params);
        if (!form.isConnected) return;
        save((previous) =>
          [cwd, ...previous.filter((path) => path !== cwd)].slice(0, 8),
        );
        resources.current?.clear();
        open("core.thread", { serverId, params: { id } });
      } catch (e) {
        setError(e as Error);
      } finally {
        busy.current = false;
      }
    });
  }
  return (
    <form onSubmit={submit} onChange={() => setError(undefined)}>
      <fieldset
        className="fields"
        style={{ border: 0, margin: 0, minWidth: 0 }}
        disabled={isPending}
      >
        <Field label="Server">
          <Select
            autoFocus={focusServer}
            value={serverId}
            onChange={(event) => select(event.target.value)}
            options={servers.map(({ id }) => {
              const disabled = !available.some((s) => s.id === id);
              return {
                value: id,
                disabled,
                label:
                  serverName(servers, id) + (disabled ? " · Unavailable" : ""),
              };
            })}
          />
        </Field>
        <Fields
          key={profileId}
          resources={resources}
          preferences={preferences}
          serverId={serverId}
          recent={recent}
          error={error}
          pending={isPending}
        />
      </fieldset>
    </form>
  );
}

export function Fields({
  resources,
  preferences,
  thread,
  serverId,
  recent,
  error,
  pending,
}: {
  serverId: string;
  resources?: Ref<EnvironmentControls>;
  preferences?: NewThreadSettings;
  recent: string[];
  error?: Error;
  thread?: CoreThreadGetResult;
  pending: boolean;
}) {
  const {
    data,
    error: unavailable,
    isLoading,
  } = useQuery(harnessList, {}, { serverId });
  const names = (data ?? [])
    .filter((h) => h.Installed && h.Modes?.includes("session"))
    .map((h) => h.Harness);
  const [chosenHarness, select] = useState<string>();
  const [chosenPolicy, choose] = useState<string>();
  const [directory, setCwd] = useState<string>();
  const [model, setModel] = useState<string>();
  const [effort, setEffort] = useState<string>();
  const selected =
    chosenHarness ?? thread?.harness ?? preferences?.lastHarness ?? "";
  const name = names.includes(selected)
    ? selected
    : thread
      ? undefined
      : names[0];
  const saved = name ? preferences?.harnesses[name] : undefined;
  const cwd = directory ?? thread?.cwd ?? "";
  const servers = useServers();
  const invalid = cwd !== "" && !cwd.startsWith("/");
  return (
    <>
      <Field label="Directory">
        <Combobox
          name="cwd"
          disabled={!!thread?.session_id}
          value={cwd}
          onChange={(event) => setCwd(event.target.value)}
          placeholder="/path/to/project"
          suggestions={recent}
          required
          aria-invalid={invalid}
          aria-describedby={invalid ? "directory-error" : undefined}
        />
      </Field>
      {invalid && (
        <ValidationMessage id="directory-error">
          Enter an absolute path on this server.
        </ValidationMessage>
      )}
      {error && (
        <ActionError server={serverName(servers, serverId)} error={error} />
      )}
      {!thread && (
        <Field label="Title">
          <TextInput name="title" placeholder="Optional" />
        </Field>
      )}
      {unavailable ? (
        <ActionError
          server={serverName(servers, serverId)}
          error={unavailable}
        />
      ) : isLoading ? (
        <Skeleton label="Loading harnesses…" rows={4} />
      ) : !names.length ? (
        <ValidationMessage>
          No session harness is installed on this server.
        </ValidationMessage>
      ) : (
        <Field label="Harness">
          <Select
            name="harness"
            disabled={!!thread?.session_id}
            options={name ? names : ["", ...names]}
            value={name ?? ""}
            onChange={(event) =>
              preferences
                ? preferences.accept(event.target.value)
                : select(event.target.value)
            }
          />
        </Field>
      )}
      {resources && (
        <RegistrationResources
          serverId={serverId}
          cwd={cwd}
          harness={name ?? ""}
          pending={pending}
          ref={resources}
        />
      )}
      {cwd.startsWith("/") && name && !unavailable && !isLoading ? (
        <Settings
          key={name}
          thread={thread}
          model={saved?.model ?? model ?? thread?.model ?? ""}
          setModel={setModel}
          effort={saved?.effort ?? effort ?? thread?.effort ?? ""}
          setEffort={setEffort}
          requested={
            saved?.permission_mode ??
            chosenPolicy ??
            (thread ? (thread.permission_mode ?? "") : "ask")
          }
          preferences={preferences}
          choose={
            preferences
              ? (value) => preferences.accept(name, "permission_mode", value)
              : choose
          }
          serverId={serverId}
          name={name}
          cwd={cwd}
          pending={pending}
        />
      ) : (
        <Submit edit={!!thread} />
      )}
    </>
  );
}

function Submit({
  edit,
  ready = false,
  pending = false,
}: {
  edit?: boolean;
  ready?: boolean;
  pending?: boolean;
}) {
  return (
    <FormFooter>
      <Button type="submit" variant="action" busy={pending} disabled={!ready}>
        {edit ? "Save settings" : "Create thread"}
      </Button>
    </FormFooter>
  );
}

type SettingsProps = {
  preferences?: NewThreadSettings;
  model: string;
  setModel: (value: string) => void;
  effort: string;
  setEffort: (value: string) => void;
  requested: string;
  choose: (mode: string) => void;
  thread?: CoreThreadGetResult;
  serverId: string;
  name: string;
  cwd: string;
  pending: boolean;
};
function Settings(props: SettingsProps) {
  const [query, inspect] = useState<{ cwd: string; model: string }>();
  const { cwd, model } = props;
  // Inspection can launch a native process. Wait until the user pauses typing.
  useEffect(() => {
    const timer = setTimeout(() => inspect({ cwd, model: model.trim() }), 220);
    return () => clearTimeout(timer);
  }, [cwd, model]);
  if (!query)
    return (
      <>
        <Skeleton label="Checking settings…" rows={3} />
        <Submit edit={!!props.thread} />
      </>
    );
  return <Inspection {...props} query={query} />;
}

function Inspection({
  preferences,
  thread,
  requested,
  choose,
  serverId,
  name,
  query,
  cwd,
  model,
  setModel,
  effort,
  setEffort,
  pending,
}: SettingsProps & {
  query: { cwd: string; model: string };
}) {
  const [draft, setDraft] = useState<{
    field: "model" | "effort";
    value: string;
  }>();
  const current =
    cwd === query.cwd &&
    model.trim() === query.model &&
    draft?.field !== "model";
  const { data, error, isLoading, stale } = useQuery(
    harnessInspect,
    { ...query, name, mode: "session" },
    { serverId },
  );
  const { profileId } = useConnection(serverId);
  const checking = (!current && !draft) || isLoading;
  const fields = useWhileLoading(
    JSON.stringify([serverId, profileId, cwd, name]),
    cwd === query.cwd ? data?.Fields : undefined,
    checking,
  );
  const server = serverName(useServers(), serverId);
  const modes = fields?.permission_mode?.Values ?? [];

  const unchanged = !!thread && !requested && thread.harness === name;
  const available = useApiAvailable({
    serverId,
    api: "core",
    version: threadCreate.version,
  });
  const ready =
    available &&
    !stale &&
    current &&
    !error &&
    !isLoading &&
    data?.Installed &&
    data.Mode === "session" &&
    (!preferences || data.Harness === name);
  const problem = ready && settingProblem(data, effort);
  const choice =
    (ready || thread || checking || !!draft) && modes.includes(requested)
      ? requested
      : "";
  function input(
    field: "model" | "effort",
    value: string,
    set: (value: string) => void,
  ) {
    const suggestions = fields?.[field]?.Values ?? [];
    const props = {
      name: field,
      placeholder: "Harness default",
      suggestions,
      disabled:
        (fields?.[field]?.Support === "unsupported" && !value) ||
        (field === "effort" && needsModel(data)),
    };
    const editing = draft?.field === field;
    function commit(next: string) {
      setDraft(undefined);
      preferences?.accept(name, field, next.trim());
    }
    const busy = field === "model" && checking;
    return (
      <span className="inspect-input">
        <Combobox
          aria-busy={busy || undefined}
          {...props}
          value={editing ? draft.value : value}
          onChange={(event) => {
            const next = event.target.value;
            if (!preferences) return set(next);
            // Native datalist selection can replace text without an input type.
            const type = (event.nativeEvent as InputEvent).inputType;
            if (
              suggestions.includes(next) &&
              (!type || type === "insertReplacementText")
            )
              commit(next);
            else setDraft({ field, value: next });
          }}
          onBlur={() => {
            if (editing) commit(draft.value);
          }}
          onKeyDown={(event) => {
            if (!editing || event.nativeEvent.isComposing) return;
            if (event.key === "Escape") setDraft(undefined);
            else if (event.key === "Enter") commit(draft.value);
            else return;
            event.preventDefault();
          }}
        />
        {busy && <Spinner />}
      </span>
    );
  }
  return (
    <>
      <Field label="Model">{input("model", model, setModel)}</Field>
      <Field label="Effort">{input("effort", effort, setEffort)}</Field>
      <Field label="Permissions">
        <Select
          name="permission_mode"
          value={choice}
          onChange={(event) => choose(event.target.value)}
          disabled={!ready}
          required={!unchanged}
          options={[
            {
              value: "",
              label: unchanged ? "Keep current policy" : "Choose permissions",
              disabled: !unchanged,
            },
            ...modes.map((mode) => ({
              value: mode,
              label: labels[mode] ?? mode,
            })),
          ]}
        />
      </Field>
      {!current || isLoading ? null : error ? (
        <ActionError server={server} error={error} />
      ) : !ready || !modes.length ? (
        <ValidationMessage>
          {data?.Notice || "No session settings are available."}
        </ValidationMessage>
      ) : problem ? (
        <ValidationMessage>{problem}</ValidationMessage>
      ) : (
        data?.Notice && <small>{data.Notice}</small>
      )}
      {ready && requested && !choice && (
        <ValidationMessage>
          {name} in session mode does not support {requested}. Supported modes
          are {modes.join(", ") || "none"}.
        </ValidationMessage>
      )}
      <Submit
        edit={!!thread}
        pending={pending}
        ready={ready && !problem && (unchanged || !!choice)}
      />
    </>
  );
}

function RegistrationResources({
  serverId,
  cwd,
  harness,
  pending,
  ref,
}: {
  serverId: string;
  cwd: string;
  harness: string;
  pending: boolean;
  ref: Ref<EnvironmentControls>;
}) {
  const env = useEnvironment({
    serverId,
    cwd: cwd.startsWith("/") ? cwd : "",
    harness,
    draftKey: "register",
    draft: "",
    setDraft: () => {},
    disabled: pending,
  });
  useImperativeHandle(ref, () => env);
  return env.panel;
}
