import { nativeMCP } from "./api";
import { useLayoutEffect, useRef, useState } from "react";
import { Button, SearchInput, Select, Skeleton } from "@tariboy/design-system";
import {
  ArrowLeft,
  BookOpen,
  Box,
  ChevronRight,
  FileText,
  Plug,
  Plus,
  RefreshCw,
} from "lucide-react";
import { useQuery } from "@tariboy/ui-sdk";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import type {
  CatalogInspectResult,
  CatalogListResult,
} from "@tariboy/library-client";
import { libraryInspect, type Entry, type Source, type Done } from "./api";
import { SourceForm, Sources, SourceTools, sourceTypes } from "./sources";
import { Editor, NewResource } from "./editor";
import { Copy, GitPublish, ImageAction, LocalImage } from "./publish";
import { Prompt } from "./prompt";
import { Connect } from "./connect";

const kinds = {
  skill: "Skills",
  prompt: "Prompts",
  "image-source": "Agent images",
  mcp: "MCP",
};
const titles = {
  skill: "skill",
  prompt: "prompt",
  "image-source": "image",
  mcp: "MCP",
};
const icons = {
  skill: BookOpen,
  prompt: FileText,
  mcp: Plug,
  "image-source": Box,
};
type Kind = keyof typeof kinds;
const kindOf = (e: Entry): Kind =>
  e.ref.kind === "image" ? "image-source" : (e.ref.kind as Kind);
function state(e: Entry) {
  if (nativeMCP(e))
    return e.status === "native"
      ? "Enabled by default"
      : e.status === "disabled"
        ? "Disabled in settings"
        : "Unverified";
  if (e.ref.kind === "image") return e.status === "remote" ? "Pull" : "Ready";
  if (e.ref.kind === "image-source") return "Build";
  return e.writable ? "Editable" : "Read only";
}
type Props = {
  loading: boolean;
  serverId: string;
  picker: React.ReactNode;
  cwd: string;
  chooseDirectory: (cwd: string) => void;
  refresh: () => void;
  threads: CoreThreadGetResult[];
  threadsError: Error | null;
  entries: Entry[];
  sources: Source[];
  allowExternalDirectories?: boolean;
  issues: NonNullable<CatalogListResult["issues"]>;
};
const cwdPlaceholder = {
  id: "cwd",
  kind: "cwd",
  name: "Working directory",
  writable: false,
};
type Page =
  | Kind
  | "add"
  | "edit"
  | "copy"
  | "publish"
  | "commit"
  | "push"
  | "extend"
  | "";
export function Catalog(props: Props) {
  const types = Object.keys(kinds) as Kind[];
  const {
    loading,
    serverId,
    cwd,
    chooseDirectory,
    entries,
    sources,
    issues,
    threads,
    picker,
    refresh,
  } = props;
  const [query, search] = useState("");
  const [scope, source] = useState("");
  const [filter, tab] = useState("All");
  const [selected, select] = useState<Entry>();
  const [form, show] = useState<Page>("");
  const [notice, notify] = useState("");
  const [version, advance] = useState(0);
  const directory = sources.find((s) => s.kind === "cwd");
  const visible = directory ? sources : [...sources, cwdPlaceholder];
  const active =
    scope === "cwd"
      ? (directory ?? cwdPlaceholder)
      : visible.find((s) => s.id === scope);
  const origin = (entry: Entry) =>
    sources.find((s) => s.id === entry.ref.source_id);
  const matches = entries.filter(
    (e) =>
      Object.hasOwn(kinds, kindOf(e)) &&
      (!scope || active?.id === e.ref.source_id) &&
      [e.name, e.description, e.ref.path, origin(e)?.name]
        .join(" ")
        .toLowerCase()
        .includes(query.trim().toLowerCase()),
  );
  const results = (kind: string) =>
    matches.filter((e) => kind === "All" || kind === kinds[kindOf(e)]);
  const rows = results(filter);
  const panel = useRef<HTMLDivElement>(null);
  const trigger = useRef("");
  const page = form || (selected ? "detail" : "");
  useLayoutEffect(() => {
    if (loading) return;
    if (page)
      panel.current?.querySelector<HTMLButtonElement>(".lib-back")?.focus();
    else if (trigger.current) {
      (
        document.getElementById(trigger.current) ??
        panel.current?.querySelector("input")
      )?.focus();
      trigger.current = "";
    }
  }, [page, version, loading]);
  if (loading) return <Skeleton label="Loading Library…" />;
  function browse(id: string, text = "") {
    select(undefined);
    show("");
    notify("");
    source(id);
    search(text);
    tab("All");
  }
  function open(entry?: Entry, form: Page = "") {
    if (!page) trigger.current = document.activeElement?.id ?? "";
    select(entry);
    show(form);
    notify("");
  }
  const done: Done = (entry, message) => {
    select(entry);
    show("");
    notify(message ?? "Saved.");
    advance((n) => n + 1);
    refresh();
  };
  function back() {
    if (form && selected) show("");
    else open();
  }
  const add = () => open(undefined, "add");
  const title = page && (
    <Button className="lib-back" onClick={back}>
      <ArrowLeft />
      {form && selected ? "Back to item" : "Back to results"}
    </Button>
  );
  return (
    <>
      <div className="lib-top">
        <div className="lib-actions">
          <h1>Library</h1>
          {picker}
        </div>
        <div className="lib-actions">
          {types.map((k) => (
            <Button
              id={"new-" + k}
              variant={k === "skill" ? "action" : "outlined"}
              key={k}
              onClick={() => open(undefined, k)}
            >
              <Plus />
              New {titles[k]}
            </Button>
          ))}
        </div>
      </div>
      <div className="lib-layout">
        <Sources
          sources={visible}
          scope={active?.id ?? scope}
          browse={(id) => browse(id === directory?.id ? "cwd" : id)}
          add={add}
        />
        <div
          className="lib-main"
          ref={panel}
          onKeyDown={(e) => {
            if (
              page &&
              e.key === "Escape" &&
              !e.defaultPrevented &&
              !e.nativeEvent.isComposing &&
              !(e.target as HTMLElement).closest("dialog,input,textarea,select")
            )
              back();
          }}
        >
          <SearchInput
            aria-label="Search all sources"
            placeholder="Search all sources…"
            value={query}
            onChange={(e) => browse("", e.target.value)}
          />
          {title}
          {notice && (
            <p className="lib-note" role="status">
              {notice}
            </p>
          )}
          {form === "prompt" || selected?.ref.kind === "prompt" ? (
            <Prompt
              key={JSON.stringify([selected?.ref, form])}
              source={selected && origin(selected)?.name}
              entry={selected}
              entries={entries}
              done={done}
              serverId={serverId}
              back={back}
              remove={() => {
                open();
                refresh();
              }}
              edit={!!form}
              onEdit={() => show("edit")}
            />
          ) : form === "add" ? (
            <SourceForm
              allowExternalDirectories={props.allowExternalDirectories}
              sources={sources}
              serverId={serverId}
              done={(id) => {
                browse(id);
                refresh();
                notify("Source connected.");
              }}
            />
          ) : form in kinds || form === "extend" ? (
            <NewResource
              key={form}
              serverId={serverId}
              kind={form === "extend" ? "image-source" : form}
              entries={entries}
              sources={sources}
              parent={selected}
              done={done}
            />
          ) : selected && nativeMCP(selected) ? (
            <section className="lib-detail">
              <h2>{selected.name}</h2>
              <p>
                {selected.description} · {state(selected)}
              </p>
              <p>
                {selected.status === "native"
                  ? "Use the MCP panel in a thread to disable this server for that thread."
                  : "Check the harness settings and project permissions. Availability cannot be changed here."}
              </p>
            </section>
          ) : selected ? (
            <Detail
              key={JSON.stringify([selected.ref, version])}
              {...props}
              entry={selected}
              source={origin(selected)}
              done={done}
              form={form}
              show={show}
              version={version}
            />
          ) : (
            <>
              {issues.map(({ source_id, message }) => (
                <div key={source_id} className="lib-note" role="alert">
                  {sources.find((s) => s.id === source_id)?.name} · {message}
                  <Button onClick={refresh}>
                    <RefreshCw />
                    Retry
                  </Button>
                </div>
              ))}
              {active?.kind === "cwd" ? (
                <div className="lib-scope">
                  <Select
                    aria-label="Working directory"
                    value={cwd}
                    onChange={(e) => chooseDirectory(e.target.value)}
                    options={[
                      { value: "", label: "Choose working directory" },
                      ...Array.from(
                        new Set(
                          [cwd, ...threads.map((t) => t.cwd)].filter(Boolean),
                        ),
                      ),
                    ]}
                  />
                  <small>
                    Library only. Thread directories stay unchanged.
                  </small>
                </div>
              ) : (
                active && (
                  <SourceTools
                    key={active.id}
                    serverId={serverId}
                    source={active}
                    done={(removed) => {
                      if (removed) browse("");
                      notify(removed ? "Source removed." : "Source refreshed.");
                      refresh();
                    }}
                  />
                )
              )}
              <div className="agent-tabs">
                {["All", ...types.map((k) => kinds[k])].map((k) => (
                  <Button
                    aria-pressed={filter === k}
                    key={k}
                    onClick={() => tab(k)}
                  >
                    {k} <small>{results(k).length}</small>
                  </Button>
                ))}
              </div>
              <div className="lib-row lib-head">
                <span>Name</span>
                <span>Source</span>
                <span>State</span>
              </div>
              {rows.map((t) => {
                const s = origin(t),
                  Icon = icons[kindOf(t)];
                const id = JSON.stringify(t.ref);
                return (
                  <Button
                    id={"lib-" + encodeURIComponent(id)}
                    key={id}
                    title={t.ref.path}
                    className="lib-row"
                    onClick={() => open(t)}
                  >
                    <span>
                      <Icon role="img" aria-label={titles[kindOf(t)]} />
                      <span>
                        <strong>{t.name}</strong>{" "}
                        <small>
                          {t.description || t.command || t.ref.path}
                        </small>
                      </span>
                    </span>
                    <span>
                      {s?.name}{" "}
                      <small>
                        {s?.kind === "cwd"
                          ? cwd.split("/").at(-1)
                          : s && sourceTypes[s.kind]}
                      </small>
                    </span>
                    <span>
                      {state(t)}
                      <ChevronRight />
                    </span>
                  </Button>
                );
              })}
              {!rows.length && (
                <div className="lib-empty">
                  <h2>
                    {scope && !matches.length
                      ? "This source is empty"
                      : "No results"}
                  </h2>
                  <Button variant="outlined" onClick={() => browse("")}>
                    Show all sources
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
      </div>
    </>
  );
}

export function MCPCommand({
  detail,
  source,
}: {
  detail: CatalogInspectResult;
  source: string;
}) {
  const { entry, args } = detail;
  return (
    <div className="lib-command">
      <h3>Local stdio command</h3>
      <p>
        {entry.name} · {source} · {entry.ref.path}
      </p>
      <code>Revision {entry.ref.revision}</code>
      <pre>
        {entry.command}
        {"\n"}Arguments {JSON.stringify(args ?? [])}
      </pre>
      <p>
        Connecting lets the harness run this command locally on the server with
        your permissions.
      </p>
    </div>
  );
}

function Detail({
  issues,
  refresh,
  entry,
  serverId,
  source,
  done,
  form,
  show,
  version,
  entries,
  sources,
  threads,
  threadsError,
}: Props & {
  entry: Entry;
  source?: Source;
  done: Done;
  form: Page;
  show: (page: Page) => void;
  version: number;
}) {
  const { ref } = entry;
  const image = ref.kind === "image";
  const [retry, setRetry] = useState(0);
  const { data: detail, error } = useQuery(
    libraryInspect,
    { ...ref, reload: version + retry },
    { serverId: image ? "" : serverId },
  );
  const Type = icons[kindOf(entry)];
  if (!image && !detail)
    return error ? (
      <>
        <p role="alert">{error.message}</p>
        <Button onClick={() => setRetry((n) => n + 1)}>Retry</Button>
      </>
    ) : (
      <Skeleton label="Loading resource…" />
    );
  const editable = source?.writable && detail?.entry.writable;
  if (form === "edit" && editable && detail)
    return (
      <Editor
        serverId={serverId}
        draft={{
          source_id: ref.source_id,
          kind: ref.kind,
          name: entry.name,
          path: ref.path,
          expected_revision: ref.revision,
          files: detail.files ?? [],
        }}
        done={done}
      />
    );
  if (form === "copy" || form === "publish")
    return (
      <Copy
        serverId={serverId}
        entry={entry}
        sources={sources}
        entries={entries}
        publish={form === "publish"}
        done={done}
      />
    );
  if (detail && (form === "commit" || form === "push"))
    return (
      <GitPublish
        serverId={serverId}
        detail={detail}
        push={form === "push"}
        done={done}
      />
    );
  const imageSource = ref.kind === "image-source";
  const unknownTag =
    image &&
    !ref.path.includes("@sha256:") &&
    issues.some((i) => i.source_id === "images");
  return (
    <article className="lib-detail">
      <small>
        <Type />
        {kinds[kindOf(entry)]} · {source?.name} · {state(entry)}
      </small>
      <h2>{entry.name}</h2>
      {entry.description && <p>{entry.description}</p>}
      {ref.kind !== "mcp" && (
        <code>
          {ref.path}
          {ref.revision !== ref.path &&
            " · " + (image ? "sha256:" : "") + ref.revision}
        </code>
      )}
      {detail?.origin && (
        <p>
          Copied from{" "}
          {sources.find((s) => s.id === detail.origin?.source_id)?.name ??
            detail.origin.source_id}{" "}
          · {detail.origin.path} · {detail.origin.revision}
        </p>
      )}
      {image && entry.status === "ready" ? (
        <LocalImage
          entry={entry}
          serverId={serverId}
          entries={entries}
          extend={() => show("extend")}
          done={done}
        />
      ) : (
        <>
          <div className="lib-actions">
            {unknownTag ? (
              <>
                <p role="alert">
                  Cannot check local tags. Reload local images before pulling.
                </p>
                <Button onClick={refresh}>Retry</Button>
              </>
            ) : (
              (image || imageSource) && (
                <ImageAction
                  serverId={serverId}
                  entry={entry}
                  entries={entries}
                  done={done}
                />
              )
            )}
            {editable && (
              <Button variant="outlined" onClick={() => show("edit")}>
                Edit
              </Button>
            )}
            {!image && ref.source_id !== "my" && (
              <Button variant="outlined" onClick={() => show("copy")}>
                Copy to My Library
              </Button>
            )}
            {ref.source_id === "my" && (
              <Button variant="outlined" onClick={() => show("publish")}>
                Publish to Source
              </Button>
            )}
            {editable && source.kind === "git" && (
              <>
                {!!detail.changes?.length && (
                  <Button variant="outlined" onClick={() => show("commit")}>
                    Commit changes
                  </Button>
                )}
                {detail.head !== detail.upstream && (
                  <Button variant="outlined" onClick={() => show("push")}>
                    Push commit
                  </Button>
                )}
              </>
            )}
          </div>
          {image && (
            <p>Pull this image to inspect its contents or extend it locally.</p>
          )}
          {detail && (
            <>
              {ref.kind === "mcp" && (
                <MCPCommand
                  detail={detail}
                  source={source?.name ?? ref.source_id}
                />
              )}
              {!imageSource && (
                <Connect
                  entry={detail.entry}
                  serverId={serverId}
                  threads={threads}
                  error={threadsError}
                />
              )}
              <h3>{imageSource ? "Image contents" : "Files"}</h3>
              {detail.files?.map((f) => (
                <div key={f.path}>
                  <strong>
                    {f.path}
                    {f.executable && " · executable"}
                  </strong>
                  <pre className="lib-body">
                    {f.omitted ? "Contents withheld by the server." : f.content}
                  </pre>
                </div>
              ))}
            </>
          )}
        </>
      )}
    </article>
  );
}
