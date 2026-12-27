import { createContext, useContext, useState, type ComponentType } from "react";
import { RpcError, type CallOptions, type RpcClient } from "@tariboy/client";
import {
  createCoreClient,
  version,
  type DaemonOperationInspectResult,
  type DaemonOperationLogsResult,
} from "@tariboy/core-client";
import {
  Skeleton,
  Button,
  Field,
  Info,
  ListItem,
  Select,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  defineModule,
  diagnosticFields,
  Link,
  serverName,
  useWhileLoading,
  useQuery,
  useServers,
  useWorkspaceContext,
  useWatch,
} from "@tariboy/ui-sdk";
import { ChevronRight, ListChecks } from "lucide-react";

const list = {
  method: "daemon.operation.list",
  version,
  bind: (rpc: RpcClient) => createCoreClient(rpc).daemon.operation.list,
};
const inspect = {
  method: "daemon.operation.inspect",
  version,
  bind: (rpc: RpcClient) => createCoreClient(rpc).daemon.operation.inspect,
};
const logs = {
  method: "daemon.operation.logs",
  version,
  bind:
    (rpc: RpcClient) =>
    async (
      { id, seq }: Pick<DaemonOperationInspectResult, "id" | "seq">,
      options?: CallOptions,
    ) => {
      const read = createCoreClient(rpc).daemon.operation.logs;
      const entries: NonNullable<DaemonOperationLogsResult> = [];
      let after = seq > BigInt(40) ? seq - BigInt(40) : BigInt(0);
      // A byte-limited page can end before the requested number of entries.
      while (after < seq) {
        const start = after;
        const page = await read(
          { id, after, limit: Number(seq - after) },
          options,
        );
        for (const entry of page ?? []) {
          if (entry.seq <= after || entry.seq > seq) continue;
          entries.push(entry);
          after = entry.seq;
        }
        if (after === start) break;
      }
      return entries;
    },
};

export const operations = defineModule({
  id: "operations",
  activate({ screens, commands, slots }) {
    screens.register({
      id: "list",
      title: "Operations",
      scope: "workspace",
      path: "operations",
      component: Operations,
    });
    screens.register({
      id: "server",
      title: "Operations",
      scope: "server",
      path: "settings/operations",
      component: ServerOperations,
    });
    commands.register({
      id: "list",
      title: "Operations",
      when: (ctx) =>
        ctx.screen !== "operations.list" &&
        !!ctx.apiAvailable?.({ api: "core", version }),
      execute: (_, nav) => nav.open("operations.list"),
    });
    slots.register("settings.navigation", {
      id: "list",
      title: "Operations",
      component: () => (
        <Link className="item" screen="operations.list">
          <ListChecks aria-hidden />
          Operations
        </Link>
      ),
    });
  },
});

function ServerOperations() {
  const { serverId } = useWorkspaceContext();
  return (
    <div className="settings-page">
      <h1>Operations</h1>
      <History serverId={serverId!} />
    </div>
  );
}

function Failure({ error }: { error: Error }) {
  return (
    <>
      <ValidationMessage>{error.message}</ValidationMessage>
      {error instanceof RpcError && (
        <Info
          rows={{ Code: String(error.code), ...diagnosticFields(error.data) }}
        />
      )}
    </>
  );
}

export const OperationServerPicker = createContext<
  ComponentType<{
    label: string;
    value: string;
    change: (value: string) => void;
    options: { value: string; label: string }[];
  }>
>(({ label, value, change, options }) => (
  <Field label={label}>
    <Select
      value={value}
      onChange={(event) => change(event.target.value)}
      options={options}
    />
  </Field>
));

function Operations() {
  const Picker = useContext(OperationServerPicker);
  const servers = useServers();
  const [selected, select] = useState("");
  const serverId =
    servers.find((server) => server.id === selected)?.id ?? servers[0]?.id;
  return (
    <div className="column thread-page">
      <h1>Operations</h1>
      {!serverId ? (
        <p>Add a server in Workspace settings.</p>
      ) : (
        <>
          <Picker
            label="Server"
            value={serverId}
            change={select}
            options={servers.map(({ id }) => ({
              value: id,
              label: serverName(servers, id),
            }))}
          />
          <History key={serverId} serverId={serverId} />
        </>
      )}
    </div>
  );
}

function History({ serverId }: { serverId: string }) {
  const [before, page] = useState<bigint>();
  const [selected, select] = useState<bigint>();
  const { data, error, isLoading } = useQuery(
    list,
    { before, limit: 20 },
    { serverId },
  );
  if (selected !== undefined)
    return (
      <>
        <Button variant="outlined" onClick={() => select(undefined)}>
          Back to operations
        </Button>
        <Details serverId={serverId} id={selected} />
      </>
    );
  return (
    <>
      {error && !data ? (
        <Failure error={error} />
      ) : isLoading ? (
        <Skeleton label="Loading operations…" rows={5} />
      ) : !data?.length ? (
        <p>No operations found.</p>
      ) : (
        data.map((op) => (
          <ListItem key={String(op.id)} onClick={() => select(op.id)}>
            {op.title || op.kind} · #{String(op.id)} · {op.status}
            <ChevronRight aria-hidden style={{ marginLeft: "auto" }} />
          </ListItem>
        ))
      )}
      {data?.length ? (
        <Button variant="outlined" onClick={() => page(data.at(-1)!.id)}>
          Older operations
        </Button>
      ) : null}
      {before !== undefined && (
        <Button variant="outlined" onClick={() => page(undefined)}>
          Latest operations
        </Button>
      )}
    </>
  );
}

function Details({ serverId, id }: { serverId: string; id: bigint }) {
  const { data, error } = useWatch(inspect, { id }, { serverId });
  if (error && !data) return <Failure error={error} />;
  if (!data) return <Skeleton label="Loading operation…" rows={4} />;
  return <Timeline serverId={serverId} operation={data} />;
}

function Timeline({
  serverId,
  operation,
}: {
  serverId: string;
  operation: DaemonOperationInspectResult;
}) {
  const { id, seq } = operation;
  const { data, error, isLoading } = useQuery(logs, { id, seq }, { serverId });
  return (
    <>
      <OperationView operation={operation} events={data} loading={isLoading} />
      {error && <Failure error={error} />}
    </>
  );
}

export function OperationView({
  operation,
  events: current,
  loading = false,
}: {
  operation: DaemonOperationInspectResult;
  events?: DaemonOperationLogsResult;
  loading?: boolean;
}) {
  const events = useWhileLoading(String(operation.id), current, loading);
  return (
    <>
      <h2>
        {operation.title || operation.kind} · #{String(operation.id)}
      </h2>
      <Info
        rows={{
          Status: operation.status,
          ...(operation.stage ? { Stage: operation.stage } : {}),
          ...diagnosticFields(operation.diagnostic),
          ...(operation.request_id
            ? { "Request ID": operation.request_id }
            : {}),
        }}
      />
      <strong>Latest log entries</strong>
      {loading && !events && <Skeleton label="Loading log entries…" rows={3} />}
      {operation.log_issue && (
        <ValidationMessage>{operation.log_issue}</ValidationMessage>
      )}
      {events !== undefined && !events?.length && <p>No entries available.</p>}
      {events?.map((event) => (
        <p key={String(event.seq)}>
          {[
            event.time,
            event.stage,
            event.code,
            event.message,
            event.request_id &&
              event.request_id !== operation.request_id &&
              "Request ID " + event.request_id,
          ]
            .filter(Boolean)
            .join(" · ")}
          {(event.current !== undefined || event.total !== undefined) && (
            <strong>
              {" "}
              · {event.current !== undefined ? String(event.current) : "–"}
              {event.total !== undefined && " / " + String(event.total)}
            </strong>
          )}
        </p>
      ))}
    </>
  );
}
