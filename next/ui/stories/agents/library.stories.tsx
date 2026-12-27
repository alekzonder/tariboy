import { useEffect, useState } from "react";
import type { StoryObj } from "@storybook/react-vite";
import type { RpcClient } from "@tariboy/client";
import type {
  CoreLibraryInspectResult as Detail,
  CoreLibrarySaveParams,
  CoreLibraryCopyParams,
  CoreLibrarySourceAddParams,
  DaemonOperationStartParams,
} from "@tariboy/core-client";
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
} from "../../features/threads/library/api";

export default { title: "Agents/Library" };

function preview(offline: boolean) {
  const scenario = createScenario("studio");
  const runtime = createRegistry();
  runtime.register(core);
  runtime.register(operations);
  const model = createWorkspaces({
    ...scenario,
    apis: () => ({ core: libraryVersion }),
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
          kind === "image"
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
      let result = "";
      return {
        ...client,
        async watch<T>(...args: Parameters<typeof client.watch<T>>) {
          const [method, , next] = args;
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
          const draft = p as CoreLibrarySaveParams;
          switch (method) {
            case "core.library.list": {
              const issues = offline
                ? [{ source_id: "team", message: "Source unavailable" }]
                : [];
              offline = false;
              return {
                sources: [...sources],
                entries: details.map((d) => d.entry),
                issues,
              } as T;
            }
            case "core.library.inspect":
              return { ...find(p as Entry["ref"]) } as T;
            case "core.library.save": {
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
            case "core.library.copy": {
              const { ref, target_id, name } = p as CoreLibraryCopyParams;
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
            case "core.library.commit": {
              const d = find((p as CoreLibraryCopyParams).ref);
              d.head = "99d41c2b";
              d.changes = [];
              return {
                commit: d.head,
                branch: d.branch,
                upstream: d.upstream,
              } as T;
            }
            case "core.library.push": {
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
            case "core.library.source.add": {
              const input = p as CoreLibrarySourceAddParams;
              const source = {
                ...input,
                writable: !!input.writable,
                id: digest(),
              };
              sources.push(source);
              return source as T;
            }
            case "core.library.source.refresh":
              return sources.find((s) => s.id === draft.source_id) as T;
            case "core.library.source.remove":
              return sources.splice(
                sources.findIndex((s) => s.id === draft.source_id),
                1,
              )[0] as T;
            case "core.thread.configure":
            case "core.thread.environment":
              return { state: "ready", revision: "", lifetime: "thread" } as T;
            case "daemon.operation.start": {
              const { method, params } = p as DaemonOperationStartParams;
              const { name, tags, ref } = params as {
                name: string;
                tags: string[];
                ref: string;
              };
              if (method !== "core.image.push")
                result = put(
                  "images",
                  "image",
                  name ? name + ":" + tags[0] : ref,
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
function Screen() {
  const nav = useNavigation();
  useEffect(() => nav.open("core.library", { serverId: "A" }), []);
  return <Workbench studio={{ namespace: "stories" }} />;
}
function Example({ offline = false }: { offline?: boolean }) {
  const [fixture] = useState(() => preview(offline));
  useEffect(() => fixture.reset, [fixture]);
  return (
    <Provider runtime={fixture.runtime} workspaces={fixture.model}>
      <Screen />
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
