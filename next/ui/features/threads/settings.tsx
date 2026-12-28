import { useRef, type FormEvent } from "react";
import type {
  CoreThreadGetResult,
  CoreThreadUpdateParams,
} from "@tariboy/core-client";
import {
  Skeleton,
  Button,
  Field,
  FormFooter,
  TextInput,
} from "@tariboy/design-system";
import {
  Link,
  useNavigation,
  useMutation,
  useServers,
  useWatch,
  useWorkspaceContext,
} from "@tariboy/ui-sdk";
import {
  serverName,
  threadGet,
  threadUpdate,
  threadUnload,
  threadRemove,
} from "./api";
import { actions } from "./commands";
import { Fields } from "./create";
import { useFiles } from "./attachments";
import { useDraft, useEnvironmentDraft } from "./delivery";
import { ActionError } from "./permissions";

export function changedSettings(
  thread: CoreThreadGetResult,
  values: FormData,
  touched: ReadonlySet<string>,
) {
  const patch: CoreThreadUpdateParams = { id: thread.id };
  for (const name of [
    "cwd",
    "harness",
    "model",
    "effort",
    "permission_mode",
  ] as const) {
    if (!touched.has(name)) continue;
    const value = values.get(name);
    if (typeof value !== "string") continue;
    const next = name === "cwd" ? value : value.trim();
    if (next !== (thread[name] ?? "")) patch[name] = next;
  }
  return patch;
}

export function ThreadAction() {
  const { serverId, params } = useWorkspaceContext();
  const target = { serverId: serverId! };
  const server = serverName(useServers(), target.serverId);
  const { id, action } = params;
  const { open } = useNavigation();
  const {
    data: thread,
    stale,
    error,
    isLoading,
  } = useWatch(threadGet, { id }, target);
  const update = useMutation(threadUpdate, {
    ...target,
    strategy: action === "rename" ? "optimistic" : "confirmed",
  });
  const unload = useMutation(threadUnload, target);
  const remove = useMutation(threadRemove, {
    ...target,
    strategy: "confirmed",
  });
  const [, setDraft] = useDraft(target.serverId, id);
  const [, clearResources] = useEnvironmentDraft(target.serverId, id);
  const files = useFiles(
    target.serverId,
    server,
    JSON.stringify([id, thread?.cwd]),
    thread?.cwd ?? "",
  );
  const root = useRef<HTMLDivElement>(null);
  const busy = useRef(false);
  const touched = useRef(new Set<string>());
  const pending = update.isPending || remove.isPending || unload.isPending;
  const failure =
    (!pending && error) || update.error || remove.error || unload.error;
  const title = Object.hasOwn(actions, action)
    ? actions[action as keyof typeof actions]
    : undefined;
  const blocked =
    !!thread?.request_id && (action === "delete" || action === "unload");
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (
      stale ||
      !thread ||
      !title ||
      pending ||
      blocked ||
      busy.current ||
      !form.reportValidity() ||
      form.querySelector("button[type=submit]:disabled")
    )
      return;
    const values = new FormData(form);
    busy.current = true;
    try {
      if (action === "delete") {
        await remove.mutate({ id });
        setDraft("");
        clearResources("");
        files.change([]);
        if (root.current) open("core.threads");
        return;
      }
      if (action === "unload") await unload.mutate({ id });
      else if (action === "rename")
        await update.mutate({ id, title: String(values.get("title")).trim() });
      else {
        const patch = changedSettings(thread, values, touched.current);
        if (Object.keys(patch).length > 1) await update.mutate(patch);
      }
      if (root.current) open("core.thread", { ...target, params: { id } });
    } catch {
      // The mutation exposes its failure beside the form.
    } finally {
      busy.current = false;
    }
  }
  return (
    <div ref={root} className="column thread-page" style={{ maxWidth: 560 }}>
      <h1>{title || "Unknown thread action"}</h1>
      {failure && <ActionError server={server} error={failure} />}
      {thread && title ? (
        <>
          <strong className="thread-title">
            {update.optimistic?.title ||
              thread.title ||
              thread.native_title ||
              "Untitled thread"}
          </strong>
          <p>
            {server} · {thread.cwd}
          </p>
          {blocked ? (
            <p>Wait for the current turn to finish or cancel it first.</p>
          ) : action === "settings" && thread.run_id ? (
            <Link
              className="item"
              screen="core.threadAction"
              {...target}
              params={{ id, action: "unload" }}
            >
              Unload before changing settings
            </Link>
          ) : (
            <form
              onSubmit={submit}
              onChange={(event) => {
                const field = event.target;
                if (
                  field instanceof HTMLInputElement ||
                  field instanceof HTMLSelectElement
                )
                  touched.current.add(field.name);
              }}
            >
              <fieldset
                className="fields"
                style={{ border: 0, margin: 0, minWidth: 0 }}
                disabled={pending || stale}
              >
                {action === "settings" ? (
                  <Fields
                    thread={thread}
                    serverId={target.serverId}
                    recent={[]}
                    pending={pending}
                  />
                ) : (
                  <>
                    {action === "rename" ? (
                      <Field label="Title">
                        <TextInput
                          name="title"
                          defaultValue={thread.title}
                          required
                        />
                      </Field>
                    ) : action === "delete" ? (
                      <p>
                        Delete this thread, its attachments and its saved draft?
                        Project files and native history stay on the server.
                      </p>
                    ) : (
                      <p>
                        Release this idle session. Its settings and draft will
                        be kept.
                      </p>
                    )}
                    <FormFooter>
                      <Button
                        type="submit"
                        variant="action"
                        danger={action === "delete"}
                        busy={pending}
                        disabled={action === "unload" && !thread.run_id}
                      >
                        {action === "delete" ? "Confirm deletion" : title}
                      </Button>
                    </FormFooter>
                  </>
                )}
              </fieldset>
            </form>
          )}
          <Link
            className="item"
            screen="core.thread"
            {...target}
            params={{ id }}
          >
            Back to thread
          </Link>
        </>
      ) : (
        !failure &&
        (isLoading && !pending ? (
          <Skeleton label="Loading thread…" rows={4} />
        ) : (
          <p role="status">{pending ? "Working…" : "Thread not found"}</p>
        ))
      )}
    </div>
  );
}
