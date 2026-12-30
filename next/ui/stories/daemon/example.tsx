import { useEffect, useState } from "react";
import { useNavigation } from "@tariboy/ui-sdk";
import { operations } from "../../features/operations";
import { createScenario } from "../../playground/scenarios";
import { Provider, useWorkbench } from "../../runtime/provider";
import { createRegistry } from "../../runtime/registry";
import { createWorkspaces } from "../../runtime/workspaces";
import { Workbench } from "../../workbench/shell";
import { core } from "../../workbench/preferences";
import { SettingsStart } from "../../workbench/daemon/daemon";
import { settingsFor } from "../../workbench/daemon/state";
import type {
  DaemonSettingsResult,
  DaemonConfigureModuleParams,
  DaemonModuleSettingsResult,
  DaemonConfigureParams,
} from "@tariboy/core-client";
import { RpcError, type RpcClient } from "@tariboy/client";
export type Scenario = {
  modules?: boolean;
  issue?: "permission" | "timeout" | "logs" | "save" | "invalid";
  logs?: boolean;
  query?: string;
  all?: boolean;
  service?: boolean;
  page?: string;
  secure?: boolean;
  restart?: boolean;
  review?: boolean;
  pending?: boolean;
  offline?: boolean;
};
const records = [
  ["14:32:18", "info", "core", "Thread resumed in /work/atlas"],
  ["14:32:15", "info", "rpc", "Client connected to the operator socket"],
  ["14:32:10", "warn", "rpc", "Slow subscriber disconnected · req_82f3"],
  ["14:31:52", "info", "core", "Operation 42 completed · image build"],
  ["14:31:08", "info", "core", "Operation 42 started · image build"],
  ["14:30:46", "error", "proxy", "Upstream timed out · req_63a9"],
  ["14:30:15", "info", "core", "Idle thread unloaded"],
  ["14:29:31", "info", "daemon", "Operator listener ready"],
  ["14:29:31", "info", "daemon", "Configuration loaded from config.yaml"],
];

function snapshot(id: string, daemon?: Scenario): DaemonSettingsResult {
  const secure = daemon?.secure;
  const running = {
    base_dir: "/home/studio/.tariboy-next",
    mode: secure ? "secure" : "local",
    listen: secure
      ? "0.0.0.0:8443"
      : id === "A"
        ? "127.0.0.1:33001"
        : "127.0.0.1:33002",
    admin_listen: secure ? "127.0.0.1:8444" : "",
  };
  const next =
    daemon?.modules && id === "A"
      ? { ...running, "tracing.enabled": "true" }
      : daemon?.pending
        ? { ...running, "logging.level": "debug" }
        : running;
  return {
    running,
    next,
    file: next,
    instance: id,
    revision: "1",
    version: "0.929.1",
    build: {
      channel: "source",
      revision: "0123456789abcdef0123456789abcdef01234567",
      commit_time: "2026-12-27T09:00:00Z",
      dirty: false,
    },
    pid: id === "A" ? 18426 : 19384,
    path: "/etc/tariboy/config.yaml",
  };
}

function Preview({ screen, daemon }: { screen: string; daemon?: Scenario }) {
  const { model } = useWorkbench();
  const nav = useNavigation();
  const ready = !!model.connections.localProfile("A");
  useEffect(() => {
    for (const id of ["A", "B"]) {
      const rpc = model.connections.localProfile(id)?.rpc;
      if (!rpc) continue;
      const issue = id === "A" ? daemon?.issue : undefined;
      const { store } = settingsFor(rpc);
      const dialog =
        id !== "A"
          ? undefined
          : daemon?.review
            ? "Review changes"
            : daemon?.pending
              ? "Reload config"
              : daemon?.restart
                ? "Restart daemon"
                : undefined;
      store.setState({
        snapshot:
          issue === "permission" || issue === "timeout"
            ? undefined
            : snapshot(id, daemon),
        error: issue === "save" ? "save" : undefined,
        dialog,
        changes:
          issue === "invalid"
            ? { thread_idle_timeout: "-1m" }
            : dialog === "Review changes"
              ? {
                  "logging.level": "debug",
                  "logging.rotation.max_size": "50MB",
                }
              : {},
      });
      if (daemon?.offline)
        model.connections.states.setState({
          [id]: {
            ...model.connections.states.getState()[id],
            status: "offline",
          },
        });
    }
    nav.open(screen, {
      serverId: "A",
      params:
        screen === "core.moduleSettings"
          ? { name: "library" }
          : { id: "1", action: "settings" },
    });
  }, [screen, model, ready]);
  return (
    <SettingsStart.Provider value={{ ...daemon, sample: true }}>
      <Workbench studio={{ namespace: "stories" }} />
    </SettingsStart.Provider>
  );
}

function withSettings(
  client: RpcClient,
  id: string,
  model: ReturnType<typeof createWorkspaces>,
  daemon?: Scenario,
): RpcClient {
  const issue = id === "A" ? daemon?.issue : undefined;
  const modules: NonNullable<DaemonModuleSettingsResult["modules"]> = [
    {
      name: "library",
      enabled: true,
      unavailable: false,
      revision: "1",
      fields: [
        {
          key: "sources.restrict_directory",
          label: "Restrict directory sources",
          hint: "New sources must be inside /home/studio/.tariboy-next/modules/library/data/sources",
          type: "boolean",
          value: "true",
        },
      ],
    },
    {
      name: "ui",
      enabled: true,
      unavailable: false,
      revision: "1",
      fields: [
        ["listen", "127.0.0.1:8080"],
        ["default_server.name", "Local"],
        ["default_server.url", ""],
        ["default_server.mode", "local"],
      ].map(([key, value]) => ({
        key,
        value,
        type: "string",
        label: "",
        hint: "",
      })),
    },
  ];
  let reads = 0;
  let logs = 0;
  const current = () =>
    settingsFor(model.connections.rpc(id)).store.getState().snapshot ??
    snapshot(id, daemon);
  return {
    ...client,
    async call<T>(...args: Parameters<typeof client.call<T>>) {
      const [method, params] = args;
      switch (method) {
        case "daemon.module-settings":
          return { instance: id, modules: structuredClone(modules) } as T;
        case "daemon.configure-module": {
          const { name, changes } = params as DaemonConfigureModuleParams;
          const item = modules.find((m) => m.name === name)!;
          for (const field of item.fields ?? [])
            field.value = changes[field.key] ?? field.value;
          item.revision += "+";
          return { instance: id, modules: [structuredClone(item)] } as T;
        }
        case "core.module.restart":
          return {} as T;
        case "daemon.settings":
          if (issue === "permission") throw new RpcError(-32003, "private");
          if (issue === "timeout" && !reads++)
            throw new DOMException("timeout", "TimeoutError");
          return current() as T;
        case "daemon.configure": {
          const data = current();
          const file = {
            ...data.file,
            ...(params as DaemonConfigureParams).changes,
          };
          return { ...data, file, next: file } as T;
        }
        case "daemon.reload": {
          const data = current();
          return {
            ...data,
            running: {
              ...data.running,
              "logging.level": data.next?.["logging.level"] ?? "info",
            },
          } as T;
        }
        case "daemon.restart": {
          const data = current();
          settingsFor(model.connections.rpc(id)).store.setState({
            snapshot: {
              ...data,
              running: data.next,
              instance: data.instance + "+",
            },
            busy: undefined,
            notice: "Daemon restarted.",
          });
          return true as T;
        }
        case "daemon.logs":
          if (issue === "logs" && ++logs === 2) throw new Error("private");
          return records
            .map(([time, level, component, message]) => ({
              time: "2026-12-27T" + time + "Z",
              level,
              component,
              message,
            }))
            .reverse() as T;
        default:
          return client.call<T>(...args);
      }
    },
  };
}

export function Example({
  scenario = "studio",
  screen = "core.newThread",
  daemon,
}: {
  scenario?: string;
  screen?: string;
  daemon?: Scenario;
}) {
  const [fixture] = useState(() => {
    const registry = createRegistry();
    registry.register(core);
    registry.register(operations);
    const source = createScenario(scenario);
    const model = createWorkspaces({
      ...source,
      servers: source.servers.map((server) =>
        daemon?.modules
          ? { ...server, name: server.id === "A" ? "Local" : "Remote" }
          : daemon?.issue && server.id === "A"
            ? { ...server, name: "Local" }
            : server,
      ),
      apis: () => ({ core: daemon?.modules ? "1.18.0" : "1.12.0" }),
      client: (id): RpcClient =>
        withSettings(source.client(id), id, model, daemon),
    });
    if (daemon) {
      const release = model.addGroup("Release");
      model.include(release, "B", true);
    }
    return { registry, model, source };
  });
  useEffect(() => fixture.source.reset, [fixture]);
  return (
    <Provider runtime={fixture.registry} workspaces={fixture.model}>
      <Preview screen={screen} daemon={daemon} />
    </Provider>
  );
}
