import { useEffect, useRef, useState, type FormEvent } from "react";
import type { CoreThreadCreateParams } from "@tariboy/core-client";
import {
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
  useMutation,
  useNavigation,
  usePreference,
  useQuery,
  useServers,
} from "@tariboy/ui-sdk";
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
      className="column"
      style={{
        maxWidth: 560,
        marginBlock: "clamp(16px, 7vh, 60px)",
        overflowWrap: "anywhere",
      }}
    >
      <h1 style={{ paddingInline: "var(--tb-space-20)" }}>New thread</h1>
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
  const { open } = useNavigation();
  const [recent, save] = usePreference<string[]>("recentDirectories", [], {
    scope: "server",
    serverId,
  });
  const { mutate, isPending } = useMutation(threadCreate, {
    serverId,
    strategy: "pending",
  });
  const [error, setError] = useState("");
  const busy = useRef(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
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
    busy.current = true;
    setError("");
    try {
      const { id } = await mutate(params);
      if (!form.isConnected) return;
      save((previous) =>
        [cwd, ...previous.filter((path) => path !== cwd)].slice(0, 8),
      );
      open("core.thread", { serverId, params: { id } });
    } catch (e) {
      setError((e as Error).message);
    } finally {
      busy.current = false;
    }
  }
  return (
    <form onSubmit={submit} onChange={() => setError("")}>
      <fieldset
        className="fields"
        style={{ border: 0, margin: 0, minWidth: 0 }}
        disabled={isPending}
      >
        <Field label="Server">
          <select
            autoFocus={focusServer}
            value={serverId}
            onChange={(event) => select(event.target.value)}
          >
            {servers.map(({ id }) => {
              const enabled = available.some((s) => s.id === id);
              return (
                <option key={id} value={id} disabled={!enabled}>
                  {serverName(servers, id)}
                  {enabled ? "" : " · Unavailable"}
                </option>
              );
            })}
          </select>
        </Field>
        <Fields
          serverId={serverId}
          recent={recent}
          error={error}
          pending={isPending}
        />
      </fieldset>
    </form>
  );
}

function Fields({
  serverId,
  recent,
  error,
  pending,
}: {
  serverId: string;
  recent: string[];
  error: string;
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
  const [selected, select] = useState("");
  const name = names.includes(selected) ? selected : names[0];
  const [cwd, setCwd] = useState("");
  const invalid = cwd !== "" && !cwd.startsWith("/");
  return (
    <>
      <Field label="Directory">
        <Combobox
          name="cwd"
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
      {error && <ValidationMessage>{error}</ValidationMessage>}
      <Field label="Title">
        <TextInput name="title" placeholder="Optional" />
      </Field>
      {unavailable ? (
        <ValidationMessage>{unavailable.message}</ValidationMessage>
      ) : isLoading ? (
        <p role="status">Loading harnesses…</p>
      ) : !names.length ? (
        <ValidationMessage>
          No session harness is installed on this server.
        </ValidationMessage>
      ) : (
        <Field label="Harness">
          <Select
            name="harness"
            options={names}
            value={name}
            onChange={(event) => select(event.target.value)}
          />
        </Field>
      )}
      {cwd.startsWith("/") && name && !unavailable ? (
        <Settings
          key={name}
          serverId={serverId}
          name={name}
          cwd={cwd}
          pending={pending}
        />
      ) : (
        <Submit />
      )}
    </>
  );
}

function Submit({
  ready = false,
  pending = false,
}: {
  ready?: boolean;
  pending?: boolean;
}) {
  return (
    <FormFooter>
      <Button type="submit" variant="action" disabled={!ready || pending}>
        {pending ? "Creating…" : "Create thread"}
      </Button>
    </FormFooter>
  );
}

type SettingsProps = {
  serverId: string;
  name: string;
  cwd: string;
  pending: boolean;
};
function Settings(props: SettingsProps) {
  const [model, setModel] = useState("");
  const [query, inspect] = useState<{ cwd: string; model: string }>();
  const { cwd } = props;
  // Inspection can launch a native process. Wait until the user pauses typing.
  useEffect(() => {
    const timer = setTimeout(() => inspect({ cwd, model: model.trim() }), 220);
    return () => clearTimeout(timer);
  }, [cwd, model]);
  if (!query)
    return (
      <>
        <p role="status">Checking settings…</p>
        <Submit />
      </>
    );
  return (
    <Inspection {...props} query={query} model={model} setModel={setModel} />
  );
}

function Inspection({
  serverId,
  name,
  query,
  cwd,
  model,
  setModel,
  pending,
}: SettingsProps & {
  query: { cwd: string; model: string };
  model: string;
  setModel: (v: string) => void;
}) {
  const [permission, choose] = useState<string>();
  const current = cwd === query.cwd && model.trim() === query.model;
  const { data, error, isLoading } = useQuery(
    harnessInspect,
    { ...query, name, mode: "session" },
    { serverId },
  );
  const fields = data?.Fields;
  const modes = fields?.permission_mode?.Values ?? [];
  const requested = permission ?? "ask";
  const choice = modes.includes(requested) ? requested : "";
  const available = useApiAvailable({
    serverId,
    api: "core",
    version: threadCreate.version,
  });
  const ready =
    available &&
    current &&
    !error &&
    !isLoading &&
    data?.Installed &&
    data.Mode === "session";
  return (
    <>
      <Field label="Model">
        <Combobox
          name="model"
          placeholder="Harness default"
          value={model}
          onChange={(event) => setModel(event.target.value)}
          suggestions={fields?.model?.Values ?? []}
          disabled={fields?.model?.Support === "unsupported"}
        />
      </Field>
      <Field label="Effort">
        <Combobox
          name="effort"
          placeholder="Harness default"
          suggestions={fields?.effort?.Values ?? []}
          disabled={fields?.effort?.Support === "unsupported"}
        />
      </Field>
      <Field label="Permissions">
        <select
          name="permission_mode"
          value={choice}
          onChange={(event) => choose(event.target.value)}
          disabled={!ready}
          required
        >
          <option value="" disabled>
            Choose permissions
          </option>
          {modes.map((mode) => (
            <option key={mode} value={mode}>
              {labels[mode] ?? mode}
            </option>
          ))}
        </select>
      </Field>
      {!current || isLoading ? (
        <p role="status">Checking settings…</p>
      ) : error ? (
        <ValidationMessage>{error.message}</ValidationMessage>
      ) : !ready || !modes.length ? (
        <ValidationMessage>
          {data?.Notice || "No session settings are available."}
        </ValidationMessage>
      ) : (
        data?.Notice && <small>{data.Notice}</small>
      )}
      <Submit pending={pending} ready={ready && !!choice} />
    </>
  );
}
