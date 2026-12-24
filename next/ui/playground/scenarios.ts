import { version } from "@tariboy/core-client";
import { createTransport } from "./transport";

export const scenarios = {
  "multiple-servers": "Two servers",
  "reading-position": "History and live gap",
  workbench: "Workbench extensions",
  "empty-workspace": "Empty workspace",
  "empty-list": "Empty thread list",
  "hundred-threads": "100 threads",
  "connection-loss": "Connection loss",
  "incompatible-api": "Incompatible API",
  "permission-request": "Permission on send",
  "multiple-permissions": "Concurrent permission requests",
  "send-error": "Reject send",
  "lost-reply": "Lost reply until reconnect",
};

export function createScenario(id: string) {
  const transports = new Map<string, ReturnType<typeof createTransport>>();
  const servers = (id === "empty-workspace" ? [] : ["A", "B"]).map((id, i) => ({
    id,
    name: "Studio " + id,
    mode: "local" as const,
    url: "http://127.0.0.1:" + (33001 + i),
  }));
  const count = id === "empty-list" ? 0 : id === "hundred-threads" ? 50 : 1;
  return {
    id,
    servers,
    apis: (serverId: string) => ({
      core: id === "incompatible-api" && serverId === "B" ? "0.0.0" : version,
    }),
    client(serverId: string) {
      let transport = transports.get(serverId);
      if (!transport) {
        const seed = Array.from({ length: count }, (_, i) => ({
          title:
            count === 1
              ? "Review release notes"
              : "Checklist " +
                (i + 1) +
                " for the December release across all supported platforms",
          cwd:
            "/projects/studio-" +
            serverId +
            "/desktop/experiments/accessibility/regression-checks",
          harness: "codex",
        }));
        transport = createTransport(seed, id);
        transports.set(serverId, transport);
      }
      return transport.client;
    },
    reset() {
      transports.forEach((t) => t.close());
      transports.clear();
    },
  };
}
