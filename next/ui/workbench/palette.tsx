import {
  matchesAgent,
  useAgentActivity,
} from "../features/threads/agents/activity";
import {
  useNavigation,
  useServers,
  serverName,
  useWorkspaceContext,
  useWorkspaceWatch,
} from "@tariboy/ui-sdk";
import {
  archivedPage,
  threadPage,
  matchesThread,
} from "../features/threads/api";
import { mergePages, pageSize } from "../features/threads/pages";
import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import {
  Skeleton,
  Caption,
  ListItem,
  Panel,
  SearchInput,
  ValidationMessage,
} from "@tariboy/design-system";
import type { SearchSource } from "@tariboy/ui-sdk";
import { useWorkbench } from "../runtime/provider";
import { useCommands, useSearch } from "../runtime/commands";
import { ResourceButton } from "./attention";

function Results({
  source,
  query,
  close,
}: {
  source: SearchSource & { owner: string };
  query: string;
  close: () => void;
}) {
  const items = useSearch(source, query);
  if (items === undefined)
    return <Skeleton label={"Searching " + source.title + "…"} />;
  if (items === null)
    return (
      <ValidationMessage>{source.title} search unavailable.</ValidationMessage>
    );
  if (!items.length) return null;
  return (
    <section>
      <Caption>{source.title}</Caption>
      {items.map((item, i) => (
        <ResourceButton key={i} item={item} close={close} />
      ))}
    </section>
  );
}

export function Palette({ close }: { close: () => void }) {
  const { runtime, group, model, scope } = useWorkbench();
  const [value, setValue] = useState("");
  const [error, setError] = useState("");
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), []);
  const query = value.trim();
  const [submitted, submit] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => submit(query), 180);
    return () => clearTimeout(timer);
  }, [query]);
  const recent = query
    ? []
    : (model.recent.get(group.id) ?? []).filter(
        (r) =>
          group.serverIds.includes(r.serverId) &&
          runtime.screens().some((s) => s.id === r.type),
      );
  const commands = useCommands().filter((c) =>
    c.title.toLowerCase().includes(query.toLowerCase()),
  );
  function keyboard(event: KeyboardEvent<HTMLDivElement>) {
    if (event.nativeEvent.isComposing) return;
    if (!["ArrowUp", "ArrowDown", "Enter", "Escape"].includes(event.key))
      return;
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close();
      return;
    }
    const buttons = Array.from(
      event.currentTarget.querySelectorAll<HTMLButtonElement>("button"),
    );
    if (!buttons.length) return;
    if (event.key === "Enter" && event.target === input.current) {
      event.preventDefault();
      buttons[0].click();
      return;
    }
    if (event.key === "Enter") return;
    event.preventDefault();
    const current = buttons.findIndex((b) => b === event.target);
    const next =
      event.key === "ArrowDown"
        ? current + 1
        : current === -1
          ? buttons.length - 1
          : current - 1;
    (buttons[next] ?? input.current)?.focus();
  }
  return (
    <Panel title="Command palette" close={close}>
      <div className="palette" onKeyDown={keyboard}>
        <div className="field">
          <SearchInput
            ref={input}
            aria-label="Search commands and resources"
            placeholder="Search commands and resources"
            value={value}
            onChange={(e) => {
              setValue(e.target.value);
              setError("");
            }}
          />
        </div>
        {error && <ValidationMessage>{error}</ValidationMessage>}
        {!!recent.length && (
          <section>
            <Caption>Recent</Caption>
            {recent.map((resource) => (
              <ResourceButton
                key={JSON.stringify(resource)}
                item={{
                  title:
                    (runtime.screens().find((s) => s.id === resource.type)
                      ?.title ?? resource.type) +
                    " " +
                    resource.id,
                  resource,
                }}
                close={close}
              />
            ))}
          </section>
        )}
        {!!commands.length && (
          <section>
            <Caption>Commands</Caption>
            {commands.map((c) => (
              <ListItem
                key={c.key}
                onClick={async () => {
                  try {
                    if (await c.run()) close();
                  } catch {
                    setError(c.title + " failed. Check access and try again.");
                  }
                }}
              >
                {c.title}
              </ListItem>
            ))}
          </section>
        )}
        {query &&
          (submitted === query ? (
            <>
              <ThreadResults query={query} close={close} />
              <AgentResults query={query} close={close} />
              <ArchiveResults query={query} close={close} />
            </>
          ) : (
            <Skeleton label="Searching threads…" />
          ))}
        {query &&
          runtime
            .search()
            .filter((source) => scope(source.owner).available)
            .map((source) => (
              <Results
                key={JSON.stringify([source.key, query])}
                source={source}
                query={query}
                close={close}
              />
            ))}
        <p role="status" className="no-results">
          No matches
        </p>
      </div>
    </Panel>
  );
}

type SearchProps = { query: string; close: () => void };
function ArchiveResults(props: SearchProps) {
  const ctx = useWorkspaceContext();
  return ctx.apiAvailable?.({ api: "core", version: archivedPage.version }) ? (
    <ThreadResults {...props} archived />
  ) : null;
}
function ThreadResults({
  query,
  close,
  archived,
}: SearchProps & { archived?: boolean }) {
  const result = useWorkspaceWatch(archived ? archivedPage : threadPage, {
    limit: pageSize,
    query,
    ...(archived ? { scope: "archived" } : {}),
  });
  // Older servers also match directories.
  const rows = mergePages(result.data).rows.filter(({ thread }) =>
    matchesThread(thread, query),
  );
  if (!rows.length && !result.errors.length && !result.isLoading) return null;
  return (
    <section>
      <Caption>{archived ? "Archived threads" : "Threads"}</Caption>
      {result.errors.map((e) => (
        <ValidationMessage key={e.serverId}>
          {e.error.message}
        </ValidationMessage>
      ))}
      {rows.map(({ thread, serverId }) => (
        <ResourceButton
          key={serverId + "/" + thread.id}
          item={{
            title: thread.title || thread.native_title || thread.cwd,
            resource: { type: "core.thread", serverId, id: thread.id },
          }}
          close={close}
        />
      ))}
      {result.isLoading && <Skeleton label="Searching threads…" />}
    </section>
  );
}

function AgentResults({ query, close }: SearchProps) {
  const { rows } = useAgentActivity();
  const servers = useServers();
  const nav = useNavigation();
  const matches = rows.filter((row) => matchesAgent(row, query));
  if (!matches.length) return null;
  return (
    <section>
      <Caption>Agents</Caption>
      {matches.map(({ serverId, value }) => {
        const { name } = value.agent;
        return (
          <ListItem
            key={serverId + "/" + name}
            onClick={() => {
              nav.open("core.agent", { serverId, params: { name } });
              close();
            }}
          >
            {name} · {serverName(servers, serverId)}
          </ListItem>
        );
      })}
    </section>
  );
}
