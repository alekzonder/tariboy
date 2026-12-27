import { useEffect, useRef, useState } from "react";
import { Settings2 } from "lucide-react";
import {
  Button,
  Checkbox,
  Choice,
  Disclosure,
  Field,
  IconButton,
  NumberInput,
  Panel,
  Select,
  SettingsForm,
  Sheet,
  Skeleton,
  TextArea,
  TextInput,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  serverName,
  useConnection,
  useMutation,
  useNavigation,
  useQuery,
  useServers,
} from "@tariboy/ui-sdk";
import type {
  CoreAgentCreateParams,
  CoreAgentGetResult as Agent,
  CoreAgentUpdateParams,
} from "@tariboy/core-client";
import { SessionChoices } from "../session";
import { ActionError } from "../permissions";
import { agentCreate, agentUpdate, imageInspect, imageList } from "./api";
import { grantsChanged, type AgentRow } from "./activity";

type Props = {
  serverId: string;
  initial?: Agent;
  imageRef?: string;
  close: () => void;
};

export function EditAgentButton({ row }: { row: AgentRow }) {
  const [visible, show] = useState(false);
  return (
    <>
      <IconButton
        icon={Settings2}
        label="Agent settings"
        disabled={row.stale}
        onClick={() => show(true)}
      />
      {visible && !row.stale && (
        <AgentSettings
          serverId={row.serverId}
          initial={row.value.agent}
          close={() => show(false)}
        />
      )}
    </>
  );
}

export function AgentSettings({ serverId, initial, imageRef, close }: Props) {
  const [selected, select] = useState(serverId);
  const [trigger] = useState(() =>
    typeof document !== "undefined" ? document.activeElement : null,
  );
  const container = useRef<HTMLDivElement>(null);
  useEffect(() => {
    container.current?.querySelector<HTMLElement>("input[type=text]")?.focus();
    return () => {
      if (trigger instanceof HTMLElement)
        trigger.focus({ preventScroll: true });
    };
  }, [trigger]);
  const { profileId } = useConnection(selected);
  const Dialog = initial ? Sheet : Panel;
  return (
    <div ref={container} className="studio agent-settings">
      <Dialog title={initial ? "Agent settings" : "New agent"} close={close}>
        {selected ? (
          <AgentForm
            key={JSON.stringify([selected, profileId, initial?.name])}
            serverId={selected}
            select={select}
            initial={initial}
            imageRef={selected === serverId ? imageRef : undefined}
            close={close}
          />
        ) : (
          <p>Connect a server in Workspace settings to create an agent.</p>
        )}
      </Dialog>
    </div>
  );
}

function pin(digest: string) {
  return digest.startsWith("sha256:") ? digest : "sha256:" + digest;
}

function patch(
  initial: Agent,
  params: CoreAgentCreateParams,
): CoreAgentUpdateParams {
  const changes: CoreAgentUpdateParams = { name: initial.name };
  if (params.image !== pin(initial.digest)) changes.image = params.image;
  if (changes.image || grantsChanged(initial.capabilities, params.capabilities))
    changes.capabilities = params.capabilities ?? [];
  for (const key of [
    "cwd",
    "model",
    "effort",
    "prompt",
    "permission_mode",
  ] as const) {
    if (params[key] !== (initial[key] ?? "")) changes[key] = params[key];
  }
  for (const key of ["timeout_seconds", "interval_seconds"] as const) {
    if (params[key] !== (initial[key] ?? 0)) changes[key] = params[key];
  }
  if (params.harness !== initial.harness) changes.harness = params.harness;
  if (params.session_policy !== (initial.session_policy ?? "fresh"))
    changes.session_policy = params.session_policy;
  return changes;
}

function AgentForm({
  serverId,
  select,
  initial: current,
  imageRef,
  close,
}: Props & { select: (id: string) => void }) {
  // Compare to the snapshot that populated the draft, even as activity refreshes.
  const [initial] = useState(current);
  const servers = useServers();
  const server = serverName(servers, serverId);
  const { open } = useNavigation();
  const root = useRef<HTMLDivElement>(null);
  const saving = useRef(false);
  const create = useMutation(agentCreate, { serverId, strategy: "confirmed" });
  const update = useMutation(agentUpdate, { serverId, strategy: "confirmed" });
  const busy = create.isPending || update.isPending;
  const list = useQuery(imageList, {}, { serverId });
  const options = new Map(
    (list.data ?? []).map(({ digest, name, tags }) => [
      pin(digest),
      name +
        (tags?.length ? ":" + tags.join(", ") : "") +
        " · " +
        digest.slice(0, 12),
    ]),
  );
  const pinned = initial && pin(initial.digest);
  if (pinned && !options.has(pinned)) options.set(pinned, initial.image);
  const [selected, setImage] = useState(pinned ?? imageRef);
  const ref = selected ?? options.keys().next().value ?? "";
  const inspection = useQuery(
    imageInspect,
    { ref },
    { serverId: ref ? serverId : "" },
  );
  const revokeOnly = !!inspection.error && !!initial && ref === pinned;
  const image = revokeOnly ? undefined : inspection.data;
  const digest = revokeOnly ? pinned : image && pin(image.digest);
  const capabilities = revokeOnly ? initial.capabilities : image?.capabilities;
  if (digest && !selected?.startsWith("sha256:")) setImage(digest);
  const assignment = !!initial && !!digest && digest !== pinned;
  const [granted, setGrants] = useState<string[]>();
  const grants =
    granted ?? (!assignment && initial ? (initial.capabilities ?? []) : []);
  const [name, setName] = useState(initial?.name ?? "");
  const [cwd, setCwd] = useState(initial?.cwd ?? "");
  const [prompt, setPrompt] = useState(initial?.prompt ?? "");
  const [persistent, setPersistent] = useState(
    initial?.session_policy === "persistent",
  );
  const [timeout, setTimeoutSeconds] = useState(
    String(initial?.timeout_seconds ?? 0),
  );
  const [interval, setIntervalSeconds] = useState(
    String(initial?.interval_seconds ?? 0),
  );
  const imageError =
    current?.digest !== initial?.digest
      ? new Error(
          "The agent image changed. Reopen settings to review its grants.",
        )
      : revokeOnly
        ? null
        : inspection.error || list.error;
  const mode = initial
    ? (initial.execution_mode ?? (initial.interactive ? "tmux" : "exec"))
    : "session";
  return (
    <SessionChoices
      agent={{ ...initial, execution_mode: mode }}
      {...{ serverId, server, cwd, busy }}
    >
      {({ params, ready, model, effort, harness, permissions, feedback }) => {
        const settings: CoreAgentCreateParams = {
          ...params,
          name,
          harness: params.harness as CoreAgentCreateParams["harness"],
          cwd,
          prompt,
          image: digest ?? "",
          capabilities: grants,
          execution_mode: "session",
          session_policy: persistent ? "persistent" : "fresh",
          timeout_seconds: Number(timeout),
          interval_seconds: Number(interval),
        };
        const changes = initial && patch(initial, settings);
        const error =
          changes?.capabilities &&
          grantsChanged(initial?.capabilities, current?.capabilities)
            ? new Error(
                "The agent grants changed. Reopen settings to review them before saving.",
              )
            : imageError;
        const enabled =
          !error &&
          (revokeOnly
            ? !!changes?.capabilities &&
              Object.keys(changes).length === 2 &&
              grants.every((g) => initial.capabilities?.includes(g))
            : ready &&
              !!name &&
              !!digest &&
              (!ref.startsWith("sha256:") || ref === digest) &&
              !list.stale &&
              !inspection.stale &&
              !inspection.isLoading &&
              (!changes || Object.keys(changes).length > 1));
        async function save() {
          if (!enabled || saving.current) return;
          saving.current = true;
          try {
            const result = changes
              ? await update.mutate(changes)
              : await create.mutate(settings);
            if (!root.current) return;
            close();
            if (!changes)
              open("core.agent", { serverId, params: { name: result.name } });
          } catch {
            // The mutation exposes its error next to the retained draft.
          } finally {
            saving.current = false;
          }
        }
        return (
          <SettingsForm
            submit={() => void save()}
            footer={
              <>
                <Button variant="outlined" onClick={close}>
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="action"
                  disabled={!enabled}
                  busy={busy}
                >
                  {initial ? "Save changes" : "Create agent"}
                </Button>
              </>
            }
          >
            <div ref={root}>
              <Disclosure title="Basics" open>
                {initial ? (
                  <small>
                    {initial.name} · {server} · {mode}
                  </small>
                ) : (
                  <>
                    <Field label="Server">
                      <Select
                        value={serverId}
                        options={servers.map(({ id }) => ({
                          value: id,
                          label: serverName(servers, id),
                        }))}
                        disabled={busy}
                        onChange={(e) => select(e.target.value)}
                      />
                    </Field>
                    <Field label="Name">
                      <TextInput
                        required
                        disabled={busy}
                        value={name}
                        onChange={(e) => setName(e.target.value)}
                        pattern="[a-z][a-z0-9_\-]{0,62}"
                        title="Start with a lowercase letter. Use lowercase letters, digits, underscores or hyphens."
                      />
                    </Field>
                  </>
                )}
                <Field label="Image">
                  <Select
                    required
                    disabled={busy || list.isLoading}
                    value={digest ?? ref}
                    options={Array.from(options, ([value, label]) => ({
                      value,
                      label,
                    }))}
                    onChange={(e) => {
                      setImage(e.target.value);
                      setGrants(undefined);
                    }}
                  />
                </Field>
                {list.isLoading || inspection.isLoading ? (
                  <Skeleton label="Loading image…" />
                ) : !ref && !list.error ? (
                  <ValidationMessage>
                    Build or pull a local image first.
                  </ValidationMessage>
                ) : null}
                {image && (
                  <>
                    <small>{digest}</small>
                    {!!image.skills?.length && (
                      <p>Skills · {image.skills.join(", ")}</p>
                    )}
                    {!!image.mcp?.length && (
                      <div>
                        <small>
                          MCP commands run with your OS permissions.
                        </small>
                        {image.mcp.map(({ name, command }) => (
                          <div key={name}>
                            <code>
                              {name} · {command}
                            </code>
                          </div>
                        ))}
                      </div>
                    )}
                    {assignment && (
                      <ValidationMessage>
                        Review grants for this new image. A different digest can
                        require a session reset before resuming.
                      </ValidationMessage>
                    )}
                  </>
                )}
                {revokeOnly && (
                  <ValidationMessage>
                    Cannot inspect this image. You can only remove existing
                    grants.
                  </ValidationMessage>
                )}
                {!!capabilities?.length && (
                  <div>
                    Grants
                    {capabilities.map((cap) => (
                      <Checkbox
                        key={cap}
                        label={cap}
                        disabled={busy}
                        checked={grants.includes(cap)}
                        onChange={(e) =>
                          setGrants(
                            e.target.checked
                              ? [...grants, cap]
                              : grants.filter((g) => g !== cap),
                          )
                        }
                      />
                    ))}
                  </div>
                )}
                <Field label="Working directory" stacked>
                  <TextInput
                    disabled={busy}
                    required={!initial || !!initial.cwd}
                    pattern="/.*"
                    title="Enter an absolute path"
                    value={cwd}
                    onChange={(e) => setCwd(e.target.value)}
                  />
                </Field>
              </Disclosure>
              <Disclosure title="Model" open>
                <div className="studio-grid">
                  {[harness, permissions, model, effort].map((field) => (
                    <div className="studio-field" key={field.label}>
                      {field.label}
                      <Choice key={params.harness} {...field} />
                    </div>
                  ))}
                </div>
                {feedback}
                <TextArea
                  label="Instructions"
                  rows={3}
                  disabled={busy}
                  value={prompt}
                  onChange={(e) => setPrompt(e.target.value)}
                />
              </Disclosure>
              <Disclosure title="Run">
                <Field label="Session policy">
                  <Select
                    disabled={busy}
                    options={["Fresh", "Persistent"]}
                    value={persistent ? "Persistent" : "Fresh"}
                    onChange={(e) =>
                      setPersistent(e.target.value === "Persistent")
                    }
                  />
                </Field>
                <Field label="Timeout (seconds)">
                  <NumberInput
                    required
                    disabled={busy}
                    min={0}
                    value={timeout}
                    onChange={(e) => setTimeoutSeconds(e.target.value)}
                  />
                </Field>
                <Field label="Interval (seconds)">
                  <NumberInput
                    required
                    disabled={busy}
                    min={0}
                    value={interval}
                    onChange={(e) => setIntervalSeconds(e.target.value)}
                  />
                </Field>
                <small>
                  Zero disables the interval. Automatic runs{" "}
                  {current?.running
                    ? "are on"
                    : "start when enabled separately"}
                  .{" "}
                  {grants.includes("mail") &&
                    "Incoming mail can trigger a run."}
                </small>
              </Disclosure>
              {!assignment &&
                persistent &&
                (initial?.reset_required ||
                  initial?.saved_session ||
                  (initial?.session_id &&
                    (changes?.harness || changes?.cwd))) && (
                  <ValidationMessage>
                    Incompatible settings can pause persistent runs. Restore the
                    saved settings or explicitly reset the session.
                  </ValidationMessage>
                )}
              {(error || create.error || update.error) && (
                <ActionError
                  server={server}
                  error={error || create.error || update.error}
                />
              )}
            </div>
          </SettingsForm>
        );
      }}
    </SessionChoices>
  );
}
