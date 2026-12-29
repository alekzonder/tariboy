import { useRef, useState } from "react";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import { Button, Checkbox, Select } from "@tariboy/design-system";
import {
  useMutation,
  useNavigation,
  useQuery,
  useRpcClient,
} from "@tariboy/ui-sdk";
import { ContextSlot } from "@tariboy/ui-sdk";
import { threadCreate } from "./api";
import {
  libraryList,
  prepareResource,
  sameResource,
  harnessName,
  threadConfigure,
  threadEnvironment,
  type Entry,
} from "./api";

function change(ref: Entry["ref"]) {
  return { add: [ref], ...(ref.kind === "mcp" ? { approved_mcp: [ref] } : {}) };
}
type Props = {
  serverId: string;
  threads: CoreThreadGetResult[];
  entry: Entry;
  error: Error | null;
};
export function Connect({ entry, serverId, threads, error }: Props) {
  const [id, pick] = useState("");
  const personal = threads.filter((t) => !t.agent && !t.archived_at);
  const selected = personal.find((t) => t.id === id);
  return (
    <>
      <h3>Use in a thread</h3>
      <Select
        aria-label="Target thread"
        value={id}
        onChange={(e) => pick(e.target.value)}
        options={[
          { value: "", label: "New thread" },
          ...personal.map((t) => ({
            value: t.id,
            label:
              (t.title || t.native_title || t.id) +
              " · " +
              t.cwd +
              " · " +
              t.harness +
              " · #" +
              t.id,
          })),
        ]}
      />
      {error && <p role="alert">{error.message}</p>}
      {id ? (
        selected && (
          <Existing
            key={id}
            entry={entry}
            thread={selected}
            serverId={serverId}
          />
        )
      ) : (
        <NewThread entry={entry} serverId={serverId} threads={personal} />
      )}
    </>
  );
}
function Existing({
  entry,
  serverId,
  thread,
}: {
  entry: Entry;
  serverId: string;
  thread: CoreThreadGetResult;
}) {
  const { id } = thread;
  const nav = useNavigation();
  const { data, error, stale } = useQuery(
    threadEnvironment,
    { id },
    { serverId },
  );
  const prepare = useMutation(prepareResource, { serverId });
  const configure = useMutation(threadConfigure, { serverId });
  const button = useRef<HTMLDivElement>(null);
  if (error) return <p role="alert">{error.message}</p>;
  if (!data || stale) return <p>Checking thread…</p>;
  const members = [
    ...(data.added ?? []),
    ...(data.included ?? []),
    ...(data.native ?? []),
  ];
  const open = () => nav.open("core.thread", { serverId, params: { id } });
  if (members.some((m) => sameResource(m, entry)))
    return <Button onClick={open}>Open thread</Button>;
  if (
    members.some(
      (m) =>
        harnessName(m) === harnessName(entry) && m.ref.kind === entry.ref.kind,
    )
  )
    return (
      <p role="alert">
        This name is already in use. Rename a local copy to use both.
      </p>
    );
  if (data.state !== "ready")
    return (
      <p>
        Wait for the current turn to finish or choose a thread that can resume.
      </p>
    );
  return (
    <div ref={button}>
      {data.can_reload && (
        <p>The idle session will unload and resume on your next message.</p>
      )}
      <Button
        variant="action"
        busy={configure.isPending || prepare.isPending}
        onClick={() =>
          prepare
            .mutate({ ref: entry.ref })
            .then(
              (ref) =>
                button.current &&
                configure.mutate({
                  id,
                  environment: { revision: data.revision, ...change(ref) },
                }),
            )
            .then(
              () => {
                if (button.current) open();
              },
              () => {},
            )
        }
      >
        {entry.ref.kind === "mcp" ? "Allow and connect" : "Connect to thread"}
      </Button>
      {prepare.error && <p role="alert">{prepare.error.message}</p>}
      {configure.error && <p role="alert">{configure.error.message}</p>}
    </div>
  );
}
function NewThread({ entry, serverId, threads }: Omit<Props, "error">) {
  const [show, expand] = useState(false);
  const [approved, allow] = useState(false);
  const [busy, wait] = useState(false);
  const [error, fail] = useState<Error>();
  const rpc = useRpcClient(serverId);
  const create = useMutation(threadCreate, { serverId });
  const nav = useNavigation();
  const mcp = entry.ref.kind === "mcp";
  if (!show)
    return (
      <Button variant="action" onClick={() => expand(true)}>
        Try in new thread
      </Button>
    );
  return (
    <form
      className="lib-form"
      onSubmit={async (e) => {
        e.preventDefault();
        const form = e.currentTarget;
        if (busy || (mcp && !approved)) return;
        const fields = new FormData(form);
        const read = (key: string) => String(fields.get(key) ?? "").trim();
        const cwd = read("cwd"),
          harness = read("harness"),
          permission_mode = read("permission_mode");
        if (!cwd.startsWith("/") || !harness || !permission_mode) return;
        wait(true);
        fail(undefined);
        try {
          const native = /^(home|cwd):/.test(entry.ref.source_id);
          if (native) {
            const { entries } = await libraryList.bind(rpc)({
              cwd,
              harness,
              source_id: entry.ref.source_id,
            });
            if (!entries.some((t) => sameResource(t, entry)))
              throw Error(
                "Choose a matching harness and directory or copy to My Library.",
              );
          }
          const env = native
            ? undefined
            : change(await prepareResource.bind(rpc)({ ref: entry.ref }));
          if (!form.isConnected) return;
          const { id } = await create.mutate({
            cwd,
            harness,
            permission_mode,
            title: read("title"),
            model: read("model"),
            effort: read("effort"),
            environment: env,
          });
          if (form.isConnected)
            nav.open("core.thread", { serverId, params: { id } });
        } catch (err) {
          fail(err as Error);
        } finally {
          wait(false);
        }
      }}
    >
      {mcp && (
        <Checkbox
          label="Allow this MCP command and revision in the new thread"
          checked={approved}
          onChange={(e) => allow(e.target.checked)}
        />
      )}
      <fieldset className="lib-form" disabled={busy || (mcp && !approved)}>
        <ContextSlot
          name="thread.fields"
          value={{
            serverId,
            recent: [...new Set(threads.map((t) => t.cwd))],
            error,
            pending: busy,
          }}
        />{" "}
      </fieldset>
    </form>
  );
}
