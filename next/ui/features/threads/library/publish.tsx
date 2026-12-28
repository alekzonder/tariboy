import { useEffect, useRef, useState } from "react";
import {
  Button,
  Checkbox,
  Field,
  Select,
  TextInput,
} from "@tariboy/design-system";
import {
  diagnosticFields,
  Link,
  useMutation,
  useQuery,
  useWatch,
} from "@tariboy/ui-sdk";
import type {
  CoreImagePullParams,
  CoreImagePushParams,
} from "@tariboy/core-client";
import type { CatalogInspectResult } from "@tariboy/library-client";
import { AgentSettings } from "../agents/settings";
import { imageInspect } from "../agents/api";
import { useAgentActivity } from "../agents/activity";
import {
  libraryCopy,
  libraryCommit,
  libraryPush,
  operationStart,
  operationInspect,
  type Source,
  type Entry,
  type Done,
} from "./api";

type Props = { serverId: string; entry: Entry; entries: Entry[]; done: Done };
export function Copy({
  serverId,
  entry,
  entries,
  sources,
  publish,
  done,
}: Props & { sources: Source[]; publish: boolean }) {
  const copy = useMutation(libraryCopy, { serverId });
  const targets = sources.filter(
    (s) => s.writable && (publish ? s.id !== "my" : s.id === "my"),
  );
  const [target, pick] = useState(targets[0]?.id ?? "");
  const taken = (name: string) =>
    entries.some(
      (e) =>
        e.ref.source_id === target &&
        e.ref.kind === entry.ref.kind &&
        e.name === name,
    );
  const [name, set] = useState(() => {
    let next = entry.name;
    for (let n = 2; taken(next); n++) next = entry.name + "-" + n;
    return next;
  });
  return (
    <form
      className="lib-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (copy.isPending || !target || taken(name)) return;
        const form = e.currentTarget;
        copy.mutate({ ref: entry.ref, target_id: target, name }).then(
          (saved) => {
            if (form.isConnected)
              done(saved, "Copy saved. The original stays unchanged.");
          },
          () => {},
        );
      }}
    >
      <h2>{publish ? "Publish to Source" : "Copy to My Library"}</h2>
      {publish && (
        <Field label="Source">
          <Select
            value={target}
            onChange={(e) => pick(e.target.value)}
            options={targets.map((s) => ({
              value: s.id,
              label: [s.name, s.branch].filter(Boolean).join(" · "),
            }))}
          />
        </Field>
      )}
      {!target && <p>Add a writable Git or directory source first.</p>}
      <Field label="Name">
        <TextInput
          required
          value={name}
          onChange={(e) => set(e.target.value)}
        />
      </Field>
      {taken(name) && (
        <p role="alert">This name is taken. Choose another name.</p>
      )}
      <p>
        Copy all files from {entry.ref.path}. Git commits and pushes are
        separate steps.
      </p>
      {copy.error && <p role="alert">{copy.error.message}</p>}
      <Button
        type="submit"
        variant="action"
        disabled={taken(name) || !target}
        busy={copy.isPending}
      >
        Save copy
      </Button>
    </form>
  );
}

export function GitPublish({
  serverId,
  detail,
  push,
  done,
}: {
  serverId: string;
  detail: CatalogInspectResult;
  push: boolean;
  done: Done;
}) {
  const { entry, changes, head, upstream, branch, repository, files } = detail;
  const commit = useMutation(libraryCommit, { serverId });
  const publish = useMutation(libraryPush, { serverId });
  const [message, set] = useState("Update " + entry.name);
  const [paths, select] = useState<string[]>([]);
  const error = commit.error ?? publish.error;
  return (
    <form
      className="lib-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (
          !head ||
          !branch ||
          !upstream ||
          commit.isPending ||
          publish.isPending
        )
          return;
        const form = e.currentTarget;
        const action = push
          ? publish.mutate({
              source_id: entry.ref.source_id,
              commit: head,
              branch,
              expected_head: upstream,
            })
          : commit.mutate({
              ref: entry.ref,
              expected_revision: head,
              message,
              paths,
            });
        action.then(
          (result) => {
            if (form.isConnected)
              done(
                entry,
                (push
                  ? "Pushed "
                  : "Local commit saved. Review before pushing. ") +
                  result.commit,
              );
          },
          () => {},
        );
      }}
    >
      <h2>{push ? "Push commit" : "Review commit"}</h2>
      <p>
        {repository} · {branch}
      </p>
      <code>HEAD {head}</code>
      {push ? (
        <>
          <code>Remote {upstream}</code>
          <p>
            Push all unpublished commits on this branch. If the remote has
            changed, resolve the conflict before retrying.
          </p>
        </>
      ) : (
        <>
          {changes?.map((c) => {
            const f = files?.find(
              (f) =>
                (entry.ref.path === "." ? "" : entry.ref.path + "/") +
                  f.path ===
                c.path,
            );
            return (
              <div key={c.path}>
                <Checkbox
                  label={
                    c.path +
                    " · " +
                    c.status +
                    " · " +
                    String(c.size) +
                    " bytes"
                  }
                  disabled={!f || f.omitted}
                  checked={paths.includes(c.path)}
                  onChange={(e) =>
                    select(
                      e.target.checked
                        ? [...paths, c.path]
                        : paths.filter((p) => p !== c.path),
                    )
                  }
                />
                <pre className="lib-body">
                  {!f || f.omitted
                    ? "Contents withheld. Review this file on the server."
                    : f.content}
                </pre>
              </div>
            );
          })}
          <Field label="Commit message">
            <TextInput
              required
              value={message}
              onChange={(e) => set(e.target.value)}
            />
          </Field>
        </>
      )}
      {error && <p role="alert">{error.message}</p>}
      <Button
        type="submit"
        variant="action"
        busy={commit.isPending || publish.isPending}
        disabled={
          !head ||
          !branch ||
          !upstream ||
          (!push && (!message.trim() || !paths.length))
        }
      >
        {push ? "Push commit" : "Commit"}
      </Button>
    </form>
  );
}

function digest(entry: Entry) {
  return "sha256:" + entry.ref.revision;
}
export function LocalImage({
  extend,
  ...props
}: Props & { extend?: () => void }) {
  const { serverId, entry } = props;
  const ref = digest(entry);
  const info = useQuery(imageInspect, { ref }, { serverId });
  const { rows } = useAgentActivity();
  const agents = rows.filter(
    (row) =>
      row.serverId === serverId &&
      row.value.agent.digest === entry.ref.revision,
  );
  const [create, show] = useState(false);
  const [publish, push] = useState(false);
  if (info.error) return <p role="alert">{info.error.message}</p>;
  if (!info.data) return <p>Inspecting image…</p>;
  const { skills, mcp, capabilities } = info.data;
  return (
    <>
      <div className="lib-actions">
        <Button variant="action" onClick={() => show(true)}>
          New agent
        </Button>
        {extend && (
          <Button variant="outlined" onClick={extend}>
            Extend locally
          </Button>
        )}
        <Button
          variant="outlined"
          aria-expanded={publish}
          onClick={() => push(!publish)}
        >
          Push to registry
        </Button>
      </div>
      {publish && <ImageAction {...props} />}
      <h3>Image contents</h3>
      {skills?.map((s) => (
        <p key={s}>Skill · {s}</p>
      ))}
      {mcp?.map((m) => (
        <p key={m.name}>
          MCP · {m.name} · {m.command}
        </p>
      ))}
      <p>Capabilities · {capabilities?.join(", ") || "None"}</p>
      {!!agents.length && <h3>Used by</h3>}
      {agents.map(({ value: { agent } }) => (
        <Link
          key={agent.name}
          screen="core.agent"
          serverId={serverId}
          params={{ name: agent.name }}
        >
          {agent.name}
        </Link>
      ))}
      {create && (
        <AgentSettings
          serverId={serverId}
          imageRef={ref}
          close={() => show(false)}
        />
      )}
    </>
  );
}
export function ImageAction({ serverId, entry, entries, done }: Props) {
  const start = useMutation(operationStart, { serverId });
  const [job, track] = useState<{ id: bigint; target: string }>();
  const build = entry.ref.kind === "image-source";
  const push = entry.ref.source_id === "images";
  const [name, setName] = useState(entry.name);
  const [tag, setTag] = useState("trial");
  const [remote, setRemote] = useState("");
  const [approval, allow] = useState("");
  const path = entry.ref.path;
  const pull =
    path.lastIndexOf(":") > path.lastIndexOf("/") ? path : path + ":latest";
  const target = build ? name + ":" + tag : push ? remote : pull;
  const existing = entries.find(
    (e) => e.ref.source_id === "images" && e.ref.path === target,
  );
  const key = JSON.stringify([target, existing?.ref.revision]);
  const needsApproval = push || !!existing;
  const valid = push
    ? /^[a-z0-9.-]+(:\d+)?\/[a-z0-9._/-]+:[a-zA-Z0-9._-]+$/.test(remote)
    : !build || (!!name.trim() && !!tag.trim());
  const label = build ? "Build locally" : push ? "Push image" : "Pull image";
  if (job)
    return (
      <Progress
        serverId={serverId}
        id={job.id}
        target={job.target}
        push={push}
        reset={() => {
          track(undefined);
          allow("");
        }}
        done={done}
      />
    );
  return (
    <form
      className="lib-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (!valid || start.isPending || (needsApproval && approval !== key))
          return;
        const params:
          | import("@tariboy/library-client").ImageBuildParams
          | CoreImagePullParams
          | CoreImagePushParams = build
          ? {
              ref: entry.ref,
              name,
              tag,
              replace_digest: existing?.ref.revision,
            }
          : push
            ? { ref: digest(entry), target }
            : { ref: target, replace_digest: existing?.ref.revision ?? "" };
        start
          .mutate({
            method: build
              ? "library.image.build"
              : push
                ? "core.image.push"
                : "core.image.pull",
            params,
          })
          .then(
            ({ operation_id }) => track({ id: operation_id, target }),
            () => {},
          );
      }}
    >
      {build && (
        <>
          <Field label="Local repository">
            <TextInput
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Field label="Tag">
            <TextInput
              required
              value={tag}
              onChange={(e) => setTag(e.target.value)}
            />
          </Field>
        </>
      )}
      {push && (
        <Field label="Registry image">
          <TextInput
            required
            placeholder="ghcr.io/team/reviewer:1.0"
            value={remote}
            onChange={(e) => setRemote(e.target.value)}
          />
        </Field>
      )}
      {valid && (
        <code>
          {push && digest(entry) + " → "}
          {target}
        </code>
      )}
      {valid && needsApproval && (
        <>
          {existing && <code>Current local digest · {digest(existing)}</code>}
          <Checkbox
            label={
              push
                ? "Replace this registry tag if it already exists"
                : "Replace this local tag"
            }
            checked={approval === key}
            onChange={(e) => allow(e.target.checked ? key : "")}
          />
        </>
      )}
      {start.error && (
        <p role="alert">
          {start.error.message} Check Operations before retrying.
        </p>
      )}
      <Button
        type="submit"
        variant="action"
        busy={start.isPending}
        disabled={!valid || (needsApproval && approval !== key)}
      >
        {label}
      </Button>
    </form>
  );
}
function Progress({
  id,
  serverId,
  target,
  done,
  push,
  reset,
}: {
  id: bigint;
  serverId: string;
  target: string;
  done: Done;
  push: boolean;
  reset: () => void;
}) {
  const { data, error, stale } = useWatch(
    operationInspect,
    { id },
    { serverId },
  );
  const { Message, Hint } = diagnosticFields(data?.diagnostic);
  const complete = useRef(false);
  const result = data?.result;
  const revision =
    result &&
    typeof result === "object" &&
    "digest" in result &&
    typeof result.digest === "string"
      ? result.digest.replace(/^sha256:/, "")
      : "";
  const success = data?.status === "succeeded" && !stale;
  useEffect(() => {
    if (!success || !revision || push || complete.current) return;
    complete.current = true;
    done(
      {
        name: target,
        writable: false,
        status: "ready",
        ref: {
          kind: "image",
          source_id: "images",
          path: target,
          revision,
        },
      },
      "Ready to test locally.",
    );
  }, [success, revision, push, target, done]);
  return (
    <div className="lib-form">
      <p role="status">
        {[target, data?.stage, data?.status ?? "Queued"]
          .filter(Boolean)
          .join(" · ")}
      </p>
      <Link screen="operations.server" serverId={serverId}>
        Operations · #{String(id)}
      </Link>
      {error && (
        <p role="alert">{error.message} Check Operations before retrying.</p>
      )}
      {data?.finished && !success && !stale && (
        <>
          <p role="alert">
            {Message || "Operation failed."} {Hint}
          </p>
          <Button onClick={reset}>Retry</Button>
        </>
      )}
      {success && !revision && <p>Check the image digest in Local images.</p>}
    </div>
  );
}
