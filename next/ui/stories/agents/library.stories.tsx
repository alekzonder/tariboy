import library from "../../../modules/library/ui/src";
import { useEffect, useState } from "react";
import { expect } from "storybook/test";
import type { StoryObj } from "@storybook/react-vite";
import type { RpcClient } from "@tariboy/client";
import type {
  CoreThreadConfigureParams,
  CoreThreadCreateResult,
  DaemonOperationStartParams,
} from "@tariboy/core-client";
import type {
  CatalogInspectResult as Detail,
  CatalogSaveParams,
  ImageFromThreadParams,
  CatalogListParams,
  CatalogCopyParams,
  SourceAddParams,
} from "@tariboy/library-client";
import { useNavigation } from "@tariboy/ui-sdk";
import { createScenario } from "../../playground/scenarios";
import { Provider } from "../../runtime/provider";
import { createRegistry } from "../../runtime/registry";
import { createWorkspaces } from "../../runtime/workspaces";
import { core } from "../../workbench/preferences";
import { Workbench } from "../../workbench/shell";
import { operations } from "../../features/operations";
import {
  libraryVersion,
  type Entry,
  type Source,
} from "../../../modules/library/ui/src/api";

export default { title: "Agents/Library" };

function preview(offline: boolean) {
  const scenario = createScenario("studio");
  const runtime = createRegistry();
  runtime.register(core);
  runtime.register(library);
  runtime.register(operations);
  const model = createWorkspaces({
    ...scenario,
    apis: () => ({ core: "1.15.0", library: libraryVersion }),
    client(id): RpcClient {
      const client = scenario.client(id);
      const sources: Source[] = [
        { id: "my", name: "My Library", kind: "local", writable: true },
        { id: "images", name: "Local images", kind: "images", writable: false },
        { id: "home:codex", name: "Codex Home", kind: "home", writable: false },
        {
          id: "home:claude",
          name: "Claude Code Home",
          kind: "home",
          writable: false,
        },
        {
          id: "home:opencode",
          name: "OpenCode Home",
          kind: "home",
          writable: false,
        },
        {
          id: "team",
          name: "team",
          kind: "git",
          branch: "main",
          writable: true,
        },
        {
          id: "superpowers",
          name: "superpowers",
          kind: "git",
          branch: "main",
          writable: false,
        },
        {
          id: "cloud",
          name: "ghcr.io/acme",
          kind: "registry",
          writable: false,
        },
      ];
      let counter = 0;
      const digest = () => (++counter).toString(16).padStart(64, "a");
      const details: Detail[] = [];
      function put(
        source_id: string,
        kind: string,
        name: string,
        description: string,
        files?: Detail["files"],
      ) {
        const path =
          kind === "prompt"
            ? "prompts/" + name + ".md"
            : kind === "image"
              ? (source_id === "cloud" ? "ghcr.io/acme/" : "") + name
              : (kind === "image-source"
                  ? "images/"
                  : kind === "skill"
                    ? "skills/"
                    : "mcp/") + name;
        const entry: Entry = {
          name,
          description,
          ref: {
            source_id,
            kind,
            path,
            revision: source_id === "cloud" ? path : digest(),
          },
          writable: !!sources.find((s) => s.id === source_id)?.writable,
          status:
            source_id === "cloud"
              ? "remote"
              : kind === "image-source"
                ? "source"
                : "ready",
        };
        const d: Detail = {
          entry,
          files: files ?? [
            {
              path: "SKILL.md",
              content:
                "---\nname: " +
                name +
                "\ndescription: " +
                description +
                "\n---\n\nRead the diff. Check correctness, coverage and edge cases. Report findings with file and line numbers.",
            },
          ],
        };
        if (kind === "mcp") {
          entry.command = "bin/playwright";
          d.args = ["--profile", "Studio A"];
        }
        if (source_id === "team") {
          d.head = d.upstream = "5f47553a";
          d.branch = "main";
          d.repository = "https://github.com/acme/agents.git";
          d.changes = d.files?.map((f) => ({
            path: path + "/" + f.path,
            status: "modified",
            sha256: "112a",
            size: BigInt(f.content.length),
          }));
        }
        details.push(d);
        return d;
      }
      if (id === "A") {
        for (const source of ["my", "superpowers"])
          put(
            source,
            "prompt",
            "writing-plans",
            "Plan a change in small steps",
            [
              {
                path: "writing-plans.md",
                content: "List each change and its verification.",
              },
            ],
          );
        put("my", "prompt", "review", "Review a change", [
          { path: "review.md", content: "Check the diff for regressions." },
        ]);
        put(
          "my",
          "skill",
          "impeccable",
          "Refine the layout, typography and interactions.",
        );
        put(
          "my",
          "mcp",
          "playwright",
          "Inspect a page and run browser checks.",
          [
            {
              path: "bin/playwright",
              content: "#!/bin/sh\nexit 0",
              executable: true,
            },
          ],
        );
        put(
          "team",
          "image-source",
          "reviewer",
          "Review changes and report regressions.",
          [
            {
              path: "Tariboyfile.yaml",
              content:
                "schema_version: 5\ncapabilities:\n  - name: mail\nskills:\n  - dir: ../../skills/release-notes",
            },
          ],
        );
        put(
          "superpowers",
          "skill",
          "code-review",
          "Check a change against its requirements.",
        );
        put("cloud", "image", "reviewer:1.2", "Published review agent for CI.");
        put(
          "superpowers",
          "skill",
          "brainstorming",
          "Explore requirements before implementation.",
        );
        put(
          "team",
          "skill",
          "release-notes",
          "Summarize user-facing changes for a release.",
        );
        put(
          "home:codex",
          "skill",
          "code-review",
          "Review Go and React changes in this checkout.",
        );
        put(
          "home:claude",
          "skill",
          "trace-errors",
          "Follow an error from logs to its source.",
        );
        put(
          "home:opencode",
          "skill",
          "check-docs",
          "Check examples and links in the guide.",
        );
        put(
          "images",
          "image",
          "developer:stable",
          "Implement changes and run tests.",
        );
      }
      const find = (ref: Entry["ref"]) =>
        details.find((d) => d.entry.ref.revision === ref.revision)!;
      const agent = {
        name: "developer",
        image: "developer:stable",
        digest: details.find((d) => d.entry.name === "developer:stable")?.entry
          .ref.revision,
        running: false,
        harness: "codex",
        cwd: "/projects/studio",
        execution_mode: "session",
        session_policy: "persistent",
        current_thread_id: "agent-thread",
      };
      const latest = {
        agent: agent.name,
        id: "42",
        digest: agent.digest,
        trigger: "manual",
        started_at: "2026-12-27T14:00:00Z",
        status: "completed",
        exit_code: 0,
        thread_id: agent.current_thread_id,
      };
      const activity = { items: [{ agent, latest }], revision: BigInt(1) };
      const additions = new Map<string, Entry[]>();
      if (id === "A")
        additions.set(agent.current_thread_id, [
          details.find((d) => d.entry.name === "release-notes")!.entry,
        ]);
      function environment(
        id: string,
        change?: CoreThreadConfigureParams["environment"],
      ) {
        const bound = id === agent.current_thread_id;
        const added = [
          ...(additions.get(id) ?? []).filter(
            (e) => !change?.remove?.some((r) => r.revision === e.ref.revision),
          ),
          ...(change?.add ?? []).map((r) => find(r).entry),
        ];
        additions.set(id, added);
        return {
          state: "ready",
          revision: added.map((e) => e.ref.revision).join("-"),
          lifetime: bound ? "persistent" : "thread",
          added,
          native: details
            .filter((d) => d.entry.ref.source_id === "home:codex")
            .map((d) => d.entry),
          included: bound
            ? [
                {
                  name: "git",
                  status: "included",
                  writable: false,
                  ref: {
                    kind: "mcp",
                    source_id: "images",
                    path: "mcp/git",
                    revision: agent.digest,
                  },
                },
              ]
            : [],
        };
      }
      let result = "";
      return {
        ...client,
        async watch<T>(...args: Parameters<typeof client.watch<T>>) {
          const [method, , next] = args;
          if (
            method === "core.thread.get" &&
            (args[1] as { id: string }).id === agent.current_thread_id
          ) {
            next({
              id: agent.current_thread_id,
              title: "Prepare release notes",
              agent: agent.name,
              harness: agent.harness,
              cwd: agent.cwd,
              status: "completed",
              iteration_id: latest.id,
            } as T);
            return async () => {};
          }
          if (id === "A" && method === "core.agent.activity") {
            next(activity as T);
            return async () => {};
          }
          if (
            method === "core.iteration.get" ||
            method === "core.iteration.list"
          ) {
            next((method === "core.iteration.get" ? latest : [latest]) as T);
            return async () => {};
          }
          if (method !== "daemon.operation.inspect")
            return client.watch(...args);
          next({
            id: BigInt(1),
            status: "running",
            stage: "Checking layers",
          } as T);
          const timer = setTimeout(
            () =>
              next({
                id: BigInt(1),
                status: "succeeded",
                result: { digest: result },
              } as T),
            500,
          );
          return async () => clearTimeout(timer);
        },
        async call<T>(...args: Parameters<typeof client.call<T>>) {
          const [method, p] = args;
          const draft = p as CatalogSaveParams;
          switch (method) {
            case "library.prompt.show":
            case "library.prompt.delete":
            case "library.prompt.edit":
            case "library.prompt.copy":
            case "library.prompt.create": {
              const { ref, name, body, description } = p as {
                ref?: Entry["ref"];
                name?: string;
                body?: string;
                description?: string;
              };
              const item = ref && find(ref);
              const content = item?.files?.[0]?.content ?? "";
              if (method === "library.prompt.show")
                return { entry: item?.entry, body: content } as T;
              if (item && method !== "library.prompt.copy")
                details.splice(details.indexOf(item), 1);
              if (method === "library.prompt.delete") return item?.entry as T;
              const title = name ?? item!.entry.name;
              return put(
                "my",
                "prompt",
                title,
                description ?? item?.entry.description ?? "",
                [{ path: title + ".md", content: body ?? content }],
              ).entry as T;
            }
            case "library.catalog.prepare": {
              const ref = (p as CatalogCopyParams).ref;
              return {
                ...ref,
                source_id: "module:library:" + ref.source_id,
              } as T;
            }
            case "library.catalog.list": {
              const issues = offline
                ? [{ source_id: "team", message: "Source unavailable" }]
                : [];
              offline = false;
              return {
                sources: [...sources],
                entries: details
                  .map((d) => d.entry)
                  .filter((e) => {
                    const { kind, harness } = p as CatalogListParams;
                    return (
                      (!kind || kind === e.ref.kind) &&
                      (!harness ||
                        !e.ref.source_id.startsWith("home:") ||
                        e.ref.source_id === "home:" + harness)
                    );
                  }),
                issues,
              } as T;
            }
            case "library.catalog.inspect":
              return { ...find(p as Entry["ref"]) } as T;
            case "library.catalog.save": {
              if (draft.expected_revision)
                details.splice(
                  details.findIndex(
                    (d) => d.entry.ref.revision === draft.expected_revision,
                  ),
                  1,
                );
              return put(
                draft.source_id,
                draft.kind,
                draft.name,
                "Saved in this workspace",
                draft.files,
              ).entry as T;
            }
            case "library.catalog.copy": {
              const { ref, target_id, name } = p as CatalogCopyParams;
              const origin = find(ref);
              const d = put(
                target_id,
                ref.kind,
                name ?? origin.entry.name,
                origin.entry.description ?? "",
                origin.files,
              );
              d.origin = ref;
              return d.entry as T;
            }
            case "library.catalog.commit": {
              const d = find((p as CatalogCopyParams).ref);
              d.head = "99d41c2b";
              d.changes = [];
              return {
                commit: d.head,
                branch: d.branch,
                upstream: d.upstream,
              } as T;
            }
            case "library.catalog.push": {
              const d = details.find(
                (d) => d.head === (p as { commit: string }).commit,
              )!;
              d.upstream = d.head;
              return {
                commit: d.head,
                branch: d.branch,
                upstream: d.upstream,
              } as T;
            }
            case "library.source.add": {
              const input = p as SourceAddParams;
              const source = {
                ...input,
                writable: !!input.writable,
                id: digest(),
              };
              sources.push(source);
              return source as T;
            }
            case "library.source.refresh":
              return sources.find((s) => s.id === draft.source_id) as T;
            case "library.source.remove":
              return sources.splice(
                sources.findIndex((s) => s.id === draft.source_id),
                1,
              )[0] as T;
            case "core.iteration.history":
              return {
                scope: "iteration",
                events: [
                  {
                    Kind: "message",
                    Text: "The release notes are ready. I found two screens that still need browser checks.",
                  },
                ],
              } as T;
            case "core.iteration.logs":
              return "Review completed." as T;
            case "core.iteration.start":
              environment(
                agent.current_thread_id,
                (p as CoreThreadConfigureParams).environment,
              );
              return latest as T;
            case "core.thread.create":
            case "core.thread.send": {
              const result = await client.call<T>(...args);
              const input = p as CoreThreadConfigureParams;
              environment(
                input.id ?? (result as CoreThreadCreateResult).id,
                input.environment,
              );
              return result;
            }
            case "core.thread.configure":
            case "core.thread.environment": {
              const input = p as CoreThreadConfigureParams;
              return environment(input.id, input.environment) as T;
            }
            case "library.image.from-thread": {
              const { id, name, instructions, resources } =
                p as ImageFromThreadParams;
              const selected = (resources ?? []).map((r) => find(r));
              const parent = environment(id).included[0]?.ref.revision;
              return {
                source_id: "my",
                kind: "image-source",
                name,
                exclusions: [
                  "Conversation and attachments",
                  "Credentials, environment variables and host paths",
                  "Thread permissions and MCP approvals",
                ],
                files: [
                  {
                    path: "Tariboyfile.yaml",
                    content: JSON.stringify(
                      {
                        schema_version: 5,
                        from: parent ? "sha256:" + parent : undefined,
                        prompts: [{ file: "./instructions.md" }],
                        skills: selected
                          .filter((d) => d.entry.ref.kind === "skill")
                          .map((d) => ({ dir: "./" + d.entry.ref.path })),
                      },
                      null,
                      2,
                    ),
                  },
                  { path: "instructions.md", content: instructions },
                  ...selected.flatMap(
                    (d) =>
                      d.files?.map((f) => ({
                        ...f,
                        path: d.entry.ref.path + "/" + f.path,
                      })) ?? [],
                  ),
                ],
              } as T;
            }
            case "daemon.operation.start": {
              const { method, params } = p as DaemonOperationStartParams;
              const { name, tag, ref } = params as {
                name: string;
                tag: string;
                ref: string;
              };
              if (method !== "core.image.push")
                result = put(
                  "images",
                  "image",
                  name ? name + ":" + tag : ref,
                  "Ready to test locally.",
                ).entry.ref.revision;
              return { operation_id: BigInt(1) } as T;
            }
            case "core.image.list":
            case "core.image.inspect": {
              const images = details
                .filter((d) => d.entry.ref.source_id === "images")
                .map(({ entry: e }) => ({
                  name: e.name.split(":")[0],
                  tags: [e.name.split(":")[1]],
                  digest: e.ref.revision,
                  skills: ["release-notes"],
                  capabilities: ["mail"],
                  mcp: [{ name: "playwright", command: "bin/playwright" }],
                }));
              return (
                method === "core.image.list"
                  ? images
                  : images.find(
                      (i) =>
                        "sha256:" + i.digest === (p as { ref: string }).ref,
                    )
              ) as T;
            }
            default:
              return client.call<T>(...args);
          }
        },
      };
    },
  });
  return { model, runtime, reset: scenario.reset };
}
type Route = { route?: "thread" | "agent" | "new" };
function Screen({ route }: Route) {
  const nav = useNavigation();
  useEffect(() => {
    if (route === "agent")
      nav.open("core.agent", { serverId: "A", params: { name: "developer" } });
    else if (route === "thread")
      nav.open("core.thread", { serverId: "A", params: { id: "1" } });
    else if (route === "new") nav.open("core.newThread");
    else nav.open("library.catalog", { serverId: "A" });
  }, [route]);
  return <Workbench studio={{ namespace: "stories" }} />;
}
function Example({ offline = false, route }: { offline?: boolean } & Route) {
  const [fixture] = useState(() => preview(offline));
  useEffect(() => fixture.reset, [fixture]);
  return (
    <Provider runtime={fixture.runtime} workspaces={fixture.model}>
      <Screen route={route} />
    </Provider>
  );
}
function story(button?: RegExp, query?: string, second?: string): StoryObj {
  return {
    render: () => <Example />,
    play: async ({ canvas, userEvent }) => {
      if (query)
        await userEvent.type(
          await canvas.findByLabelText("Search all sources"),
          query,
        );
      if (button)
        await userEvent.click(
          await canvas.findByRole("button", { name: button }),
        );
      if (second)
        await userEvent.click(
          await canvas.findByRole("button", { name: second }),
        );
    },
  };
}
export const Catalog = story();
export const GlobalSearch = story(undefined, "review");
export const ReadOnlySkill = story(/code-review.*superpowers/);
export const NewSkill = story(/^New skill$/);
export const NewMcp = story(/^New MCP$/);
export const NewImage = story(/^New image$/);
export const AddSource = story(/^Add source$/);
export const GitPublish = story(
  /release-notes.*team/,
  undefined,
  "Commit changes",
);
export const BuildFromStore = story(/reviewer.*team.*Build/);
export const PullFromRegistry = story(/reviewer:1.2.*ghcr/);
export const PushToRegistry = story(
  /developer:stable.*Local images/,
  undefined,
  "Push to registry",
);
export const SourceUnavailable = () => <Example offline />;
export const EmptySearch = story(undefined, "missing-tool");
export const LocalImage = story(/developer:stable.*Local images/);
export const McpConsent = story(/playwright.*My Library/);

function suggestions(route: Route["route"], text: string): StoryObj {
  return {
    render: () => <Example route={route} />,
    play: async ({ canvas, userEvent }) => {
      await userEvent.type(await canvas.findByLabelText("Message"), text);
      await canvas.findByRole("listbox");
    },
  };
}
export const AgentSuggestions = suggestions("agent", "Check the pages with $");
export const ThreadSuggestions = suggestions("thread", "Use $code");
export const NewThreadSuggestions = suggestions("new", "Review with $");
export const ImageFromThread: StoryObj = {
  render: () => <Example route="agent" />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(
      await canvas.findByRole("button", { name: "Create image from thread" }),
    );
    await userEvent.type(
      await canvas.findByLabelText("Image name"),
      "release-reviewer",
    );
    await userEvent.type(
      await canvas.findByLabelText("Role instructions"),
      "Check the release notes against the changes in this branch.",
    );
  },
};

export const PromptFilters = suggestions("thread", "Use $");
export const PromptShortcuts = suggestions("thread", "Use $p");
export const MatchingNames = suggestions("thread", "Use $p/writing");
export const MixedResults = suggestions("thread", "Use $review");
export const NoMatches: StoryObj = {
  render: () => <Example route="thread" />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.type(await canvas.findByLabelText("Message"), "$m/unknown");
    await canvas.findByText(/No matches/);
  },
};
export const Inserted: StoryObj = {
  render: () => <Example route="thread" />,
  play: async ({ canvas, userEvent }) => {
    const input = await canvas.findByLabelText("Message");
    await userEvent.type(input, "Please $p/review");
    await userEvent.click(
      await canvas.findByRole("option", { name: /review/ }),
    );
    await canvas.findByDisplayValue("Please Check the diff for regressions.");
  },
};
export const NewPrompt = story(/^New prompt$/);
export const EditPrompt = story(/writing-plans.*My Library/, undefined, "Edit");
export const RemotePrompt = story(/writing-plans.*superpowers/);
export const IndependentCopy: StoryObj = {
  ...RemotePrompt,
  play: async (context) => {
    await RemotePrompt.play?.(context);
    const { canvas, userEvent } = context;
    for (const name of [
      "Copy to My Library",
      "Save prompt",
      "Delete",
      "Confirm delete",
    ])
      await userEvent.click(await canvas.findByRole("button", { name }));
    await expect(
      await canvas.findByRole("button", { name: /writing-plans.*superpowers/ }),
    ).toBeVisible();
    await expect(canvas.getAllByText("writing-plans")).toHaveLength(2);
  },
};
