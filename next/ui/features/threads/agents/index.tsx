import { useState } from "react";
import { Plus, Bot, Box, Folder } from "lucide-react";
import {
  Button,
  IconButton,
  SearchInput,
  Skeleton,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  Link,
  serverName,
  useServers,
  useWorkspaceContext,
} from "@tariboy/ui-sdk";
import {
  agentState,
  needsYou,
  matchesAgent,
  useAgentActivity,
  type AgentRow,
} from "./activity";
import { AgentSettings } from "./settings";
import { AgentConversation } from "./conversation";
import { basename } from "../launch";

export function NewAgentButton({ compact = false }: { compact?: boolean }) {
  const [visible, open] = useState(false);
  const { serverId } = useWorkspaceContext();
  const servers = useServers();
  return (
    <>
      {compact ? (
        <IconButton icon={Plus} label="New agent" onClick={() => open(true)} />
      ) : (
        <Button variant="action" onClick={() => open(true)}>
          <Plus />
          New agent
        </Button>
      )}
      {visible && (
        <AgentSettings
          serverId={serverId ?? servers[0]?.id ?? ""}
          close={() => open(false)}
        />
      )}
    </>
  );
}

export function AgentStatus({ row }: { row: AgentRow }) {
  const state = row.stale ? "Stale" : agentState(row);
  return (
    <small className="agent-state" data-value={state}>
      {state}
    </small>
  );
}

export function ActivityErrors({
  errors,
}: Pick<ReturnType<typeof useAgentActivity>, "errors">) {
  const servers = useServers();
  return errors.map(({ serverId, error }) => (
    <ValidationMessage key={serverId}>
      {serverName(servers, serverId)} · {error.message}
    </ValidationMessage>
  ));
}

export function AgentScreen() {
  const { serverId, params } = useWorkspaceContext();
  const { rows, loading, errors } = useAgentActivity();
  const row = rows.find(
    (r) => r.serverId === serverId && r.value.agent.name === params.name,
  );
  if (!row) {
    const error = errors.find((e) => e.serverId === serverId);
    if (error) return <ActivityErrors errors={[error]} />;
    return loading ? (
      <Skeleton label="Loading agent…" />
    ) : (
      <p>Agent not found.</p>
    );
  }
  return <AgentConversation row={row} />;
}

export function AgentOverview() {
  const { screen } = useWorkspaceContext();
  const servers = useServers();
  const needs = screen === "core.needsYou";
  const { rows, loading, errors } = useAgentActivity();
  const [query, search] = useState("");
  const [filter, select] = useState("All");
  const matches = rows.filter(
    (row) => (!needs || needsYou(row)) && matchesAgent(row, query),
  );
  const by = (f: string) =>
    matches.filter(
      (row) =>
        f === "All" ||
        (f === "Needs you" ? needsYou(row) : agentState(row) === f),
    );
  const results = by(filter);
  return (
    <div className="agent-index">
      <div className="line">
        <h1>{needs ? "Needs you" : "All agents"}</h1>
        {!needs && <NewAgentButton />}
      </div>
      <SearchInput
        aria-label="Filter results"
        placeholder="Search by name, image or directory…"
        value={query}
        onChange={(e) => search(e.target.value)}
      />
      {!needs && (
        <div className="agent-tabs">
          {["All", "Working", "Needs you", "Idle"].map((f) => (
            <Button
              key={f}
              aria-pressed={filter === f}
              onClick={() => select(f)}
            >
              {f}
              <small>{by(f).length}</small>
            </Button>
          ))}
        </div>
      )}
      <ActivityErrors errors={errors} />
      {loading && <Skeleton label="Loading agents…" />}
      <div className="agent-index-row">
        <span>Name</span>
        <span>Status</span>
        <span>Image</span>
        <span>Last trigger</span>
        <span>Auto</span>
      </div>
      {results.map((row) => {
        const {
          serverId,
          value: { agent, latest },
        } = row;
        return (
          <Link
            key={serverId + "/" + agent.name}
            className="item agent-index-row"
            screen="core.agent"
            serverId={serverId}
            params={{ name: agent.name }}
          >
            <span>
              <Bot />
              <strong>{agent.name}</strong>
              <small>
                <Folder />
                {agent.cwd && basename(agent.cwd) + " · "}
                {serverName(servers, serverId)}
              </small>
            </span>
            <AgentStatus row={row} />
            <span className="agent-index-image">
              <Box />
              {agent.image.replace("@sha256:", "@\nsha256:")}
            </span>
            <span>{latest?.trigger || "No runs"}</span>
            <span>{agent.running ? "On" : "Off"}</span>
          </Link>
        );
      })}
      {!loading && !errors.length && !results.length && (
        <p role="status">
          {needs && !query
            ? "Nothing needs your attention."
            : !rows.length
              ? "No agents yet."
              : "No matches. Try another name or filter."}
        </p>
      )}
    </div>
  );
}
