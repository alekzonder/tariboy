import { version } from "@tariboy/core-client";
import { createTransport } from "./transport";

export const scenarios = {
  studio: "Project conversations",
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
  const now = Date.now();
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
          timestamp:
            count > 1
              ? new Date(
                  now - (i * 60 + (serverId === "A" ? 1 : 31)) * 60000,
                ).toISOString()
              : undefined,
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
        transport = createTransport(
          id === "studio" ? studioThreads(serverId) : seed,
          id,
        );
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

function studioThreads(server: string) {
  const threads: [string, string, string, number, string][] = [
    [
      "A",
      "tariboy",
      "Fix image validation",
      4,
      "The builder now reports the line number and the invalid field before starting a build.",
    ],
    [
      "B",
      "tariboy-store",
      "Review release notes",
      28,
      "The release notes cover the new images. I found one missing example for the developer image.",
    ],
    [
      "A",
      "docs",
      "Document the module API",
      91,
      "I drafted an example with a toolbar command and a sidebar section. Both use the shared client.",
    ],
    [
      "A",
      "tariboy",
      "Stream tool output",
      1440,
      "Tool output now appears in the conversation as it arrives. Reconnecting resumes from the last event.",
    ],
    [
      "B",
      "tariboy-store",
      "Update base images",
      1560,
      "The base image includes the latest Go toolchain. The developer image inherits the same version.",
    ],
    [
      "A",
      "docs",
      "Simplify quickstart",
      2880,
      "The first example now opens a thread in an existing project directory.",
    ],
    [
      "B",
      "tariboy",
      "Trace a failed build",
      4200,
      "The build stopped while reading Tariboyfile.yaml. The manifest declares a field that the schema does not recognize.",
    ],
    [
      "A",
      "tariboy",
      "Restore keyboard shortcuts",
      5900,
      "Search opens with Ctrl+K or Cmd+K. Escape returns focus to the previous control.",
    ],
  ];
  return threads
    .filter(([id]) => id === server)
    .map(([, project, title, minutes, answer]) => ({
      cwd: "/projects/" + project,
      title,
      harness: "codex",
      model: "GPT-5.4",
      effort: "medium",
      sample: { minutes, answer },
    }));
}
