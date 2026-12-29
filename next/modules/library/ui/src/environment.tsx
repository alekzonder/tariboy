import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentProps,
  type SyntheticEvent,
} from "react";
import {
  BookOpen,
  FileText,
  Box,
  Check,
  Lock,
  Plug,
  Plus,
  X,
} from "lucide-react";
import { compatible } from "@tariboy/client";
import type { CoreThreadConfigureParams } from "@tariboy/core-client";
import {
  Button,
  Panel,
  SearchInput,
  type Composer,
} from "@tariboy/design-system";
import { useConnection, useMutation, useQuery } from "@tariboy/ui-sdk";
import { useSlotContext, type FirstResources } from "@tariboy/ui-sdk";
import { nativeMCP, imageInspect } from "./api";
import {
  promptShow,
  libraryInspect,
  composerList,
  libraryVersion,
  prepareResource,
  sourceId,
  sameResource,
  harnessName,
  threadConfigure,
  threadEnvironment,
  type Entry,
} from "./api";
import { MCPCommand } from "./catalog";
import { ThreadImage } from "./thread-image";
import "./environment.css";

type Change = CoreThreadConfigureParams["environment"];
type Action = (env?: Change) => void;
type Candidate = {
  entry: Entry;
  start?: number;
  connected?: boolean;
  mute?: boolean;
};
type Kind = "skill" | "mcp";
const kinds = { skill: "Skills", mcp: "MCP" };
const key = ({ ref }: Entry) =>
  JSON.stringify([ref.source_id, ref.kind, ref.path, ref.revision]);
const has = (list: Entry[], e: Entry) => list.some((t) => sameResource(t, e));
const native = ({ ref }: Entry) => /^(home|cwd|native):/.test(ref.source_id);
const token = /[\p{L}\p{N}_.-]/u;

function shifted(items: Candidate[], before: string, after: string) {
  let left = 0,
    right = 0;
  while (left < before.length && before[left] === after[left]) left++;
  while (
    right < Math.min(before.length, after.length) - left &&
    before.at(-1 - right) === after.at(-1 - right)
  )
    right++;
  return items.flatMap<Candidate>(({ entry, start, connected, mute }) => {
    if (start === undefined) return [{ entry, connected, mute }];
    const end = start + entry.name.length + 1;
    if (start >= before.length - right) start += after.length - before.length;
    else if (end > left) return [];
    if (
      (start && token.test(after[start - 1])) ||
      /^\.*[\p{L}\p{N}_-]/u.test(after.slice(start + entry.name.length + 1))
    )
      return [];
    return [{ entry, start, connected }];
  });
}

function Consent({
  serverId,
  items,
  source,
  accept,
  close,
  immediate,
  checking,
}: {
  serverId: string;
  items: Entry[];
  source: (e: Entry) => string;
  accept: () => void;
  close: () => void;
  immediate: boolean;
  checking: boolean;
}) {
  const [index, next] = useState(0);
  const item = items[index];
  const { data, error, stale } = useQuery(libraryInspect, item.ref, {
    serverId,
  });
  const last = index === items.length - 1;
  return (
    <Panel title={"Connect " + item.name + "?"} close={close}>
      <div className="lib env-detail">
        {error ? (
          <p role="alert">{error.message}</p>
        ) : data &&
          !stale &&
          sameResource(item, data.entry) &&
          data.entry.command ? (
          <>
            <MCPCommand detail={data} source={source(item)} />
            <Button
              variant="action"
              disabled={checking}
              onClick={() => (last ? accept() : next(index + 1))}
            >
              {!last
                ? "Allow and review next"
                : immediate
                  ? "Allow and connect"
                  : "Allow and send"}
            </Button>
          </>
        ) : (
          <p>Checking command…</p>
        )}
        <Button className="env-cancel" onClick={close}>
          Cancel
        </Button>
      </div>
    </Panel>
  );
}

export function Suggestions() {
  const { connect, selection, ...props } = useSlotContext(
    "composer.suggestions",
  );
  const {
    serverId,
    threadId,
    cwd,
    harness,
    draft,
    setDraft,
    draftKey,
    activity,
    agent,
    live,
    exportId = threadId,
    exportDigest,
    disabled,
  } = props;
  const { profileId, apis, status } = useConnection(serverId);
  const available = compatible(apis?.library, libraryVersion);
  const online = available && status === "connected" && !!harness;
  const target = online ? serverId : "";
  const [reload, bump] = useState(0);
  const refresh = () => bump((n) => n + 1);
  const [saved, save, restoring] = selection;
  const [dialog, open] = useState<Kind | "image">();
  const [query, filter] = useState("");
  const [error, warn] = useState("");
  const [review, confirm] = useState<{
    items: Entry[];
    accept: () => void;
    scope: string;
    composition: string;
    immediate: boolean;
  }>();
  const [cursor, move] = useState<number>();
  const [index, point] = useState(0);
  const input = useRef<HTMLTextAreaElement>(null);
  const composing = useRef(false);
  const id = useId();
  const scope = JSON.stringify([
    serverId,
    profileId,
    draftKey,
    threadId,
    cwd,
    harness,
    agent?.digest,
    agent?.name,
    agent?.session_policy,
  ]);
  const reviewScope = JSON.stringify([
    scope,
    agent && activity,
    live,
    draft,
    saved,
    online,
    disabled,
  ]);
  const [last, remember] = useState(scope);
  if (last !== scope) {
    remember(scope);
    open(undefined);
    confirm(undefined);
    move(undefined);
    warn("");
  }
  const request = useRef(0);
  const inserted = useRef<{ text: string; caret: number } | undefined>(
    undefined,
  );
  const prompt = useMutation(promptShow, { serverId });
  const [promptError, report] = useState("");
  const fragment =
    cursor === undefined
      ? undefined
      : draft.slice(0, cursor).match(/(?:^|\s)\$([\p{L}\p{N}_./-]*)$/u)?.[1];
  const catalog = useQuery(
    composerList,
    { cwd, harness, reload },
    { serverId: dialog || saved || fragment !== undefined ? target : "" },
  );
  const current = useQuery(
    threadEnvironment,
    { id: threadId ?? "", reload, activity },
    { serverId: threadId ? target : "" },
  );
  const image = useQuery(
    imageInspect,
    { ref: "sha256:" + agent?.digest },
    { serverId: agent && !threadId ? target : "" },
  );
  const resource = useMutation(prepareResource, { serverId });
  const configure = useMutation(threadConfigure, { serverId });
  const env = threadId && !current.stale ? current.data : undefined;
  const data = !catalog.stale ? catalog.data : undefined;
  const inventory = (data?.entries ?? []).filter(
    (e) => e.ref.kind === "skill" || e.ref.kind === "mcp",
  );
  function included(name: string, kind: Kind): Entry {
    return {
      name,
      status: "included",
      writable: false,
      ref: {
        kind,
        source_id: "images",
        path: (kind === "skill" ? "skills/" : "mcp/") + name,
        revision: agent!.digest,
      },
    };
  }
  const defaults = threadId
    ? [...(env?.included ?? []), ...(env?.native ?? []), ...(env?.added ?? [])]
    : [
        ...(image.data?.skills ?? []).map((name) => included(name, "skill")),
        ...(image.data?.mcp ?? []).map((m) => included(m.name, "mcp")),
        ...inventory.filter(native),
      ];
  const source = (e: Entry) =>
    e.ref.source_id === "images"
      ? "Agent image"
      : (data?.sources.find((s) => s.id === sourceId(e.ref.source_id))?.name ??
        e.ref.source_id);
  let items: Candidate[] = [];
  let invalid = false;
  try {
    const parsed = JSON.parse(saved || "[]");
    if (
      !Array.isArray(parsed) ||
      !parsed.every(
        (c) =>
          typeof c.entry?.name === "string" &&
          (c.connected === undefined || typeof c.connected === "boolean") &&
          (c.start === undefined ||
            (Number.isSafeInteger(c.start) && c.start >= 0)) &&
          typeof c.entry.ref?.path === "string" &&
          typeof c.entry.ref.source_id === "string" &&
          typeof c.entry.ref?.revision === "string" &&
          ["skill", "mcp"].includes(c.entry.ref.kind) &&
          (c.mute === undefined ||
            (c.mute === true &&
              nativeMCP(c.entry) &&
              c.start === undefined &&
              !c.connected)),
      )
    )
      invalid = true;
    else items = parsed;
  } catch {
    invalid = true;
  }
  const staleMention = items.some(
    ({ entry, start }) =>
      start !== undefined && !draft.startsWith("$" + entry.name, start),
  );
  const muted = items.filter((c) => c.mute).map((c) => c.entry);
  const availableByDefault = defaults.filter(
    (e) => !nativeMCP(e) || e.status === "native",
  );
  const connected = availableByDefault.filter((e) => !has(muted, e));
  const choices = [
    ...connected,
    ...inventory.filter((e) => !native(e) && !has(connected, e)),
  ];
  const selected = items
    .filter((c) => !c.mute)
    .map((c) => c.entry)
    .filter((e, i, all) => all.findIndex((t) => sameResource(t, e)) === i);
  const mentioned = items.filter((c) => c.connected).map((c) => c.entry);
  const disconnected = mentioned.find(
    (e) => !connected.some((t) => t.name === e.name && sameResource(t, e)),
  );
  const missingPanelItem =
    disconnected &&
    items.find(
      (c) => c.start === undefined && sameResource(c.entry, disconnected),
    );
  const pending = selected.filter(
    (e) => !has(connected, e) && !has(mentioned, e),
  );
  const busy = disabled || configure.isPending || resource.isPending;
  const loading = threadId ? !env : !!agent && (!image.data || !!image.stale);
  const issue =
    catalog.error ?? (threadId ? current.error : agent ? image.error : null);
  const state = live ? "next_manual" : env?.state;
  const lifetime = agent?.session_policy ?? env?.lifetime;
  const statusText =
    state === "wait" || state === "next_manual"
      ? "Keep this draft and send it manually after the current turn."
      : state === "resume_required"
        ? "This session cannot reload. Choose a resumable thread to change resources."
        : env?.can_reload
          ? "Changing resources unloads this session. It resumes on your next message."
          : "";
  const unavailable =
    muted.some((e) => !!threadId || !has(availableByDefault, e)) ||
    !!disconnected ||
    staleMention ||
    invalid ||
    selected.some(
      (e) => !choices.some((t) => t.name === e.name && sameResource(t, e)),
    );
  // Thread timestamps trigger a refetch. Only a changed snapshot invalidates the review.
  const composition = () =>
    JSON.stringify([
      env?.revision,
      state,
      lifetime,
      env?.can_reload,
      connected.map(key),
    ]);
  if (
    review &&
    (review.scope !== reviewScope ||
      issue ||
      (!loading &&
        data &&
        (review.composition !== composition() ||
          review.items.some((e) => !has(inventory, e)) ||
          (!review.immediate && unavailable))))
  )
    confirm(undefined);
  const guard = useRef("");
  const currentKey = reviewScope + composition();
  useLayoutEffect(() => {
    guard.current = currentKey;
    return () => {
      guard.current = "";
    };
  }, [currentKey]);
  const blocked =
    !!error ||
    !!configure.isPending ||
    !!resource.isPending ||
    !!restoring ||
    unavailable ||
    !!(
      (pending.length || muted.length) &&
      (!online || loading || !data || (state && state !== "ready"))
    );
  const immediate = !!threadId && state === "ready" && !live;
  const serialize = (next: Candidate[]) =>
    next.length
      ? JSON.stringify(next, [
          "entry",
          "start",
          "connected",
          "mute",
          "ref",
          "name",
          "kind",
          "path",
          "revision",
          "source_id",
        ])
      : "";
  const persist = (next: Candidate[]) => save(serialize(next));
  function bound(e: Entry) {
    return (
      connected.find((t) => sameResource(t, e))?.ref ?? {
        ...e.ref,
        source_id: "module:library:" + sourceId(e.ref.source_id),
      }
    );
  }
  function firstResources(): FirstResources | undefined {
    if (!selected.length) return;
    const leading = draft.length - draft.trimStart().length;
    return {
      expected: selected.map(bound),
      draft: serialize(
        items
          .filter((c) => !c.mute)
          .map(({ entry, start }) => ({
            entry,
            start: start === undefined ? undefined : start - leading,
            connected: true,
          })),
      ),
    };
  }
  function clear() {
    if (saved) save((current) => (current === saved ? "" : current));
    warn("");
    move(undefined);
    refresh();
  }
  function change(text: string) {
    request.current++;
    report("");
    if (items.length) persist(shifted(items, draft, text));
    warn("");
    setDraft(text);
  }
  function prepare(action: Action, entries = pending, now = false) {
    if (busy || (!now && blocked)) return;
    const expected = now
      ? []
      : selected.filter((e) => has(connected, e)).map(bound);
    const remove =
      !now && muted.length ? { remove: muted.map((e) => e.ref) } : undefined;
    if (!entries.length)
      return action(expected.length ? { expected, ...remove } : remove);
    const mcp = entries.filter((e) => e.ref.kind === "mcp");
    const accept = async () => {
      try {
        const add = await Promise.all(
          entries.map(({ ref }) => resource.mutate({ ref, agent: !!agent })),
        );
        if (guard.current !== currentKey) return;
        action({
          ...(env && { revision: env.revision }),
          add,
          ...remove,
          ...(expected.length && { expected }),
          ...(mcp.length && {
            approved_mcp: add.filter((ref) => ref.kind === "mcp"),
          }),
        });
      } catch (reason) {
        if (guard.current === currentKey) warn(String(reason));
      }
    };
    if (mcp.length)
      confirm({
        scope: reviewScope,
        composition: composition(),
        items: mcp,
        accept,
        immediate: now,
      });
    else accept();
  }
  function configureNow(entry: Entry, remove: boolean) {
    if (!env || !threadId || !immediate || busy) return;
    const apply: Action = (environment) => {
      if (environment)
        void configure.mutate({ id: threadId, environment }).then(() => {
          if (!remove)
            persist(
              items.flatMap((c) =>
                !sameResource(c.entry, entry)
                  ? [c]
                  : c.start === undefined
                    ? []
                    : [{ ...c, connected: true }],
              ),
            );
          refresh();
        }, refresh);
    };
    if (remove) apply({ revision: env.revision, remove: [entry.ref] });
    else if (nativeMCP(entry))
      apply({ revision: env.revision, add: [entry.ref] });
    else prepare(apply, [entry], true);
  }
  const filters = [
    { prefix: "skills", kind: "skill", title: "Skills", icon: BookOpen },
    { prefix: "prompts", kind: "prompt", title: "Prompts", icon: FileText },
    { prefix: "mcp", kind: "mcp", title: "MCP", icon: Plug },
  ];
  const [head, tail, extra] = (fragment ?? "").toLowerCase().split("/");
  const kindFilter = filters.find(
    (f) => head === f.prefix || head === f.prefix[0],
  );
  const visible =
    fragment !== undefined &&
    !dialog &&
    online &&
    extra === undefined &&
    (tail === undefined || !!kindFilter);
  const needle = tail ?? head;
  const shortcuts = filters.filter(
    (f) => tail === undefined && f.prefix.startsWith(head),
  );
  const byName = (e: Entry) => e.name.toLowerCase().includes(needle);
  const found = visible
    ? [
        ...shortcuts,
        ...[
          ...choices,
          ...(data?.entries ?? []).filter((e) => e.ref.kind === "prompt"),
        ]
          .filter(
            (e) =>
              (tail === undefined || kindFilter?.kind === e.ref.kind) &&
              (byName(e) ||
                source(e).toLowerCase().includes(needle) ||
                e.description?.toLowerCase().includes(needle)),
          )
          .sort((a, b) => Number(byName(b)) - Number(byName(a))),
      ]
    : [];
  const active = found.length ? index % found.length : 0;
  function choose(entry: Entry | (typeof filters)[number]) {
    if ("prefix" in entry || entry.ref.kind === "prompt") {
      if (cursor === undefined || fragment === undefined || busy || restoring)
        return;
      const start = cursor - fragment.length - 1;
      const suffix = draft.slice(cursor).replace(/^[\p{L}\p{N}_./-]*/u, "");
      const el = input.current;
      const seq = ++request.current;
      report("");
      function valid() {
        return (
          guard.current === currentKey &&
          seq === request.current &&
          el?.isConnected &&
          el.value === draft &&
          el.selectionStart === cursor &&
          el.selectionEnd === cursor
        );
      }
      function replace(value: string, more = false) {
        const text = draft.slice(0, start) + value + suffix;
        const caret = start + value.length;
        inserted.current = more ? undefined : { text, caret };
        change(text);
        point(0);
        move(more ? caret : undefined);
        requestAnimationFrame(() => {
          if (!el?.isConnected || el.value !== text) return;
          el.focus();
          el.setSelectionRange(caret, caret);
        });
      }
      if ("prefix" in entry) return replace("$" + entry.prefix + "/", true);
      void prompt.mutate({ ref: entry.ref }).then(
        (result) => {
          if (!valid()) return;
          if (!sameResource(entry, result.entry))
            return report("Prompt changed. Refresh and try again.");
          replace(result.body.replace(/\r\n?/g, "\n"));
        },
        (err) => {
          if (valid()) report(err.message);
        },
      );
      return;
    }

    const conflict = [...connected, ...pending].find(
      (e) =>
        harnessName(e) === harnessName(entry) &&
        e.ref.kind === entry.ref.kind &&
        !sameResource(e, entry),
    );
    if (conflict && !has(connected, entry)) {
      move(undefined);
      warn(
        entry.name +
          " is already included from " +
          source(conflict) +
          ". Rename a local copy to use both.",
      );
      return;
    }
    warn("");
    if (dialog) {
      if (nativeMCP(entry) && !threadId)
        return persist(
          has(muted, entry)
            ? items.filter((c) => !c.mute || !sameResource(c.entry, entry))
            : [...items, { entry, mute: true }],
        );
      if (immediate) return configureNow(entry, has(connected, entry));
      return persist(
        has(pending, entry)
          ? items.filter((c) => !sameResource(c.entry, entry))
          : [...items, { entry }],
      );
    }
    if (
      cursor === undefined ||
      fragment === undefined ||
      busy ||
      restoring ||
      loading
    )
      return;
    const start = cursor - fragment.length - 1;
    const suffix = draft.slice(cursor).replace(/^[\p{L}\p{N}_./-]*/u, "");
    const insertion = "$" + entry.name + (suffix ? "" : " ");
    const text = draft.slice(0, start) + insertion + suffix;
    const next = shifted(
      items.filter((c) => c.start !== start),
      draft,
      text,
    );
    next.push({ entry, start, connected: has(connected, entry) });
    persist(next);
    setDraft(text);
    move(undefined);
    const el = input.current;
    requestAnimationFrame(() => {
      if (!el?.isConnected || el.value !== text) return;
      el.focus();
      const caret = start + insertion.length + Number(/^\s/.test(suffix));
      el.setSelectionRange(caret, caret);
    });
  }
  function locate(e: SyntheticEvent<HTMLTextAreaElement>) {
    const el = e.currentTarget;
    input.current = el;
    const pos = el.selectionStart;
    if (inserted.current?.text === el.value && inserted.current.caret === pos)
      return;
    inserted.current = undefined;
    point(0);
    const selected = items.some(({ entry, start }) => {
      if (start === undefined) return false;
      const end = start + 1 + entry.name.length;
      return (
        pos >= end &&
        /^\.*$/.test(el.value.slice(end, pos)) &&
        el.value.startsWith("$" + entry.name, start)
      );
    });
    move(
      !composing.current && !selected && pos === el.selectionEnd
        ? pos
        : undefined,
    );
  }
  const completion: ComponentProps<typeof Composer>["completion"] = {
    "aria-autocomplete": "list",
    "aria-controls": found.length ? id : undefined,
    "aria-activedescendant": found.length ? id + active : undefined,
    onChange: locate,
    onSelect: locate,
    onBlur: () => {
      request.current++;
      move(undefined);
    },
    onCompositionStart: () => {
      composing.current = true;
      move(undefined);
    },
    onCompositionEnd: (e) => {
      composing.current = false;
      locate(e);
    },
    onKeyDown: (e) => {
      if (e.nativeEvent.isComposing) return;
      if (composing.current) {
        if (e.key === "Enter") e.preventDefault();
        return;
      }
      if (!visible) return;
      if (e.key === "Escape") {
        request.current++;
        move(undefined);
      } else if (
        e.key === "Enter" &&
        !e.shiftKey &&
        (!found.length || !data || loading || restoring)
      )
        e.preventDefault();
      else if (!found.length) return;
      else if (e.key === "ArrowDown") point((active + 1) % found.length);
      else if (e.key === "ArrowUp")
        point((active + found.length - 1) % found.length);
      else if ((e.key === "Enter" || e.key === "Tab") && !e.shiftKey)
        choose(found[active]);
      else return;
      e.preventDefault();
      e.stopPropagation();
    },
  };
  const close = () => {
    open(undefined);
    warn("");
    filter("");
  };
  const notice =
    error ||
    ((pending.length || disconnected) && issue?.message) ||
    (disconnected &&
      !loading &&
      (threadId || data) &&
      (missingPanelItem
        ? disconnected.name +
          " is no longer connected. Reconnect it in " +
          (disconnected.ref.kind === "skill" ? "Skills" : "MCP") +
          " or remove it from the draft."
        : "$" +
          disconnected.name +
          " is no longer connected. Remove the mention or select it again.")) ||
    (unavailable && !loading && data
      ? "A selected resource changed or is unavailable. Remove it and select the current version."
      : "");
  const filtered = [
    ...choices,
    ...defaults.filter((e) => nativeMCP(e) && !has(connected, e)),
  ].filter(
    (e) =>
      e.ref.kind === dialog &&
      (e.name + " " + source(e)).toLowerCase().includes(query.toLowerCase()),
  );
  const panel = (available || saved) && (
    <div className="env-tools">
      {(Object.keys(kinds) as Kind[]).map((kind) => (
        <Button
          key={kind}
          aria-haspopup="dialog"
          disabled={!online || busy || !!restoring}
          onClick={() => {
            open(kind);
            refresh();
          }}
        >
          {kind === "skill" ? <BookOpen /> : <Plug />}
          {kinds[kind]}{" "}
          {((threadId ? env : data) || (agent && kind === "mcp")) &&
            connected.filter((e) => e.ref.kind === kind).length}
        </Button>
      ))}
      {exportId && (
        <Button
          aria-label="Create image from thread"
          disabled={!online || busy || !!restoring}
          onClick={() => open("image")}
        >
          <Box />
          Create image
        </Button>
      )}
      {!(pending.length || muted.length) && !notice && (
        <small>Type $ to search</small>
      )}
      {muted.map((e) => (
        <Button
          key={key(e)}
          disabled={busy}
          onClick={() =>
            persist(items.filter((c) => !c.mute || !sameResource(c.entry, e)))
          }
        >
          Undo disable {e.name}
          <X />
        </Button>
      ))}
      {pending.map((e) => (
        <Button
          key={key(e)}
          aria-label={
            "Remove " + e.name + " · " + source(e) + " · On send from draft"
          }
          disabled={busy}
          onClick={() =>
            persist(items.filter((c) => !sameResource(c.entry, e)))
          }
        >
          <span>
            {e.name} · {source(e)} · On send
          </span>
          <X />
        </Button>
      ))}
      {pending.length > 0 && lifetime === "fresh" && (
        <small>One manual run only</small>
      )}
      {pending.length > 0 && statusText && (
        <small role="status">{statusText}</small>
      )}
      {missingPanelItem && !loading && (
        <Button
          disabled={busy}
          onClick={() => persist(items.filter((c) => c !== missingPanelItem))}
        >
          Remove {missingPanelItem.entry.name} from draft
        </Button>
      )}
      {(invalid || staleMention) && (
        <Button onClick={clear}>Clear invalid selection</Button>
      )}
      {notice && !dialog && <p role="alert">{notice}</p>}
      {visible && (
        <div className="env-matches prompt-menu">
          {promptError && <strong role="alert">{promptError}</strong>}
          {found.length ? (
            <>
              <div id={id} role="listbox" aria-label="Suggestions">
                {found.map((e, i) => {
                  const filter = "prefix" in e;
                  const Icon = filter
                    ? e.icon
                    : e.ref.kind === "prompt"
                      ? FileText
                      : e.ref.kind === "skill"
                        ? BookOpen
                        : Plug;
                  return (
                    <button
                      type="button"
                      className={
                        shortcuts.length && i === shortcuts.length
                          ? "prompt-divider"
                          : undefined
                      }
                      role="option"
                      aria-selected={i === active}
                      tabIndex={-1}
                      key={filter ? e.prefix : key(e)}
                      id={id + i}
                      ref={
                        i === active
                          ? (el) => el?.scrollIntoView?.({ block: "nearest" })
                          : undefined
                      }
                      onMouseDown={(event) => event.preventDefault()}
                      onClick={() => choose(e)}
                    >
                      <Icon aria-hidden />
                      {filter ? (
                        <>
                          <span>{e.title}</span>
                          <code>${e.prefix}/</code>
                          <code className="prompt-alias">${e.prefix[0]}/</code>
                        </>
                      ) : (
                        <>
                          <span>{e.name}</span>
                          <small className="prompt-description">
                            {e.description}
                          </small>
                          <small className="prompt-source">
                            {e.ref.kind === "prompt"
                              ? "Prompt"
                              : e.ref.kind === "skill"
                                ? "Skill"
                                : "MCP"}{" "}
                            · {source(e)}
                          </small>
                          {has(connected, e) && (
                            <Check aria-label="Connected" />
                          )}
                        </>
                      )}
                    </button>
                  );
                })}
              </div>
              <small className="prompt-hint">
                Enter{" "}
                {"prefix" in found[active]
                  ? "Open"
                  : found[active].ref.kind === "prompt"
                    ? "Insert"
                    : "Mention"}{" "}
                · Tab Complete · Esc Close
              </small>
            </>
          ) : (
            <strong role="status">
              {issue?.message ??
                (!data || loading
                  ? "Checking resources…"
                  : "No matches. Try a shorter search.")}
            </strong>
          )}
        </div>
      )}
      {dialog === "image" && exportId && (
        <ThreadImage
          serverId={serverId}
          id={exportId}
          digest={exportDigest}
          source={source}
          close={close}
        />
      )}
      {dialog && dialog !== "image" && (
        <Panel
          title={dialog === "skill" ? "Skills" : "MCP servers"}
          close={close}
        >
          <div className="env-list">
            {lifetime === "fresh" && (
              <p>New additions apply to one manual run.</p>
            )}
            {lifetime === "persistent" && (
              <p>
                Connected resources stay available to future runs of this
                session, including automatic runs.
              </p>
            )}
            {statusText && <p>{statusText}</p>}
            {notice && <p role="alert">{notice}</p>}
            {configure.error && <p role="alert">{configure.error.message}</p>}
            {issue && <p role="alert">{issue.message}</p>}
            <SearchInput
              aria-label={"Search " + kinds[dialog]}
              value={query}
              onChange={(e) => filter(e.target.value)}
              placeholder="Search by name or source"
            />
            {(!data || loading) && !issue && (
              <p role="status">Checking resources…</p>
            )}
            {filtered.map((e) => {
              const added = has(env?.added ?? [], e);
              const server = nativeMCP(e);
              const locked = server
                ? !["native", "muted"].includes(e.status) ||
                  (!!threadId && !immediate)
                : has(connected, e) && (!added || !immediate);
              const action = server
                ? e.status === "disabled"
                  ? "Disabled in settings"
                  : e.status === "unverified"
                    ? "Unverified"
                    : has(connected, e)
                      ? "Disable"
                      : "Enable"
                : locked
                  ? "Included"
                  : added
                    ? "Disconnect"
                    : immediate
                      ? "Connect"
                      : has(pending, e)
                        ? "Remove"
                        : "Add";
              return (
                <Button
                  key={key(e)}
                  disabled={locked || busy || loading}
                  title={e.ref.path + " · " + e.ref.revision}
                  onClick={() => choose(e)}
                >
                  <span>
                    {e.name}
                    <small>
                      {source(e)} · {e.ref.revision.slice(0, 12)}
                    </small>
                  </span>
                  {action}
                  {locked ? (
                    <Lock />
                  ) : (server && has(connected, e)) ||
                    added ||
                    (!immediate && has(pending, e)) ? (
                    <X />
                  ) : (
                    <Plus />
                  )}
                </Button>
              );
            })}
            {data && !filtered.length && (
              <p>No {kinds[dialog]} resources available.</p>
            )}
            {data?.issues.map((i) => (
              <small key={i.source_id}>{i.message}</small>
            ))}
            <Button onClick={refresh}>Refresh</Button>
          </div>
        </Panel>
      )}
      {review && review.scope === reviewScope && online && !busy && (
        <Consent
          serverId={serverId}
          items={review.items}
          source={source}
          immediate={review.immediate}
          checking={loading || !data}
          close={() => confirm(undefined)}
          accept={() => {
            confirm(undefined);
            review.accept();
          }}
        />
      )}
    </div>
  );
  const controls = {
    completion: available ? completion : undefined,
    change,
    prepare,
    clear,
    firstResources,

    hasSelection: !!selected.length || !!muted.length,
    blocked,
  };
  const latest = useRef(controls);
  useLayoutEffect(() => {
    latest.current = controls;
  });
  const menu = controls.completion;
  const targetId = menu?.["aria-controls"],
    activeId = menu?.["aria-activedescendant"];
  useLayoutEffect(
    () =>
      connect({
        get completion() {
          return latest.current.completion;
        },
        get blocked() {
          return latest.current.blocked;
        },
        get hasSelection() {
          return latest.current.hasSelection;
        },
        prepare: (action) => latest.current.prepare(action),
        change: (text) => latest.current.change(text),
        firstResources: () => latest.current.firstResources(),
        clear: () => latest.current.clear(),
      }),
    [connect, blocked, controls.hasSelection, targetId, activeId],
  );
  return panel;
}
