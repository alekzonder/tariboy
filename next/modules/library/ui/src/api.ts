import { createCoreClient } from "@tariboy/core-client";
import {
  createLibraryClient,
  version as libraryVersion,
  type CatalogListParams,
  type CatalogPrepareParams,
  type CatalogListResult,
  type CatalogSaveResult,
} from "@tariboy/library-client";
import type { RpcClient, CallOptions } from "@tariboy/client";

export type Entry = CatalogSaveResult;
export type Source = NonNullable<CatalogListResult["sources"]>[number];
export type Done = (entry: Entry, message?: string) => void;
export { libraryVersion };
export const prepareResource = {
  method: "library.catalog.prepare",
  version: libraryVersion,
  bind:
    (rpc: RpcClient) =>
    async (p: CatalogPrepareParams, options?: CallOptions) => {
      const result = await createLibraryClient(rpc).catalog.prepare(p, options);
      const { ref } = p;
      if (
        result.source_id !== "module:library:" + ref.source_id ||
        result.path !== ref.path ||
        result.revision !== ref.revision ||
        result.kind !== ref.kind
      )
        throw Error(
          "The prepared resource does not match your selection. Review it again.",
        );
      return result;
    },
};
export const sourceId = (id: string) => id.replace(/^module:library:/, "");

export const nativeMCP = (e: Entry) =>
  e.ref.kind === "mcp" && e.ref.source_id.startsWith("native:");

export const harnessName = (e: Entry) =>
  e.ref.kind === "mcp" && !nativeMCP(e) ? "tb_" + e.name : e.name;

export function sameResource(a: Entry, b: Entry) {
  return (
    sourceId(a.ref.source_id) === sourceId(b.ref.source_id) &&
    a.ref.kind === b.ref.kind &&
    a.ref.path === b.ref.path &&
    a.ref.revision === b.ref.revision
  );
}

export const libraryList = {
  method: "library.catalog.list",
  version: libraryVersion,
  bind:
    (rpc: RpcClient) =>
    async (
      {
        cwd,
        harness,
        kind,
        query,
        source_id,
        cursor,
      }: CatalogListParams & { reload?: number },
      options?: CallOptions,
    ) => {
      const { list } = createLibraryClient(rpc).catalog;
      const entries: Entry[] = [];
      const issues = new Map<
        string,
        NonNullable<CatalogListResult["issues"]>[number]
      >();
      const seen = new Set<string>();
      for (;;) {
        const page = await list(
          { cwd, harness, kind, query, source_id, cursor },
          options,
        );
        entries.push(...(page.entries ?? []));
        for (const issue of page.issues ?? [])
          issues.set(issue.source_id, issue);
        if (!page.next)
          return {
            allowExternalDirectories: page.allow_external_directories,
            sources: page.sources ?? [],
            entries,
            issues: [...issues.values()],
          };
        if (seen.has(page.next))
          throw Error("Library changed during loading. Retry the search.");
        seen.add(page.next);
        cursor = page.next;
      }
    },
};
export const libraryInspect = {
  method: "library.catalog.inspect",
  version: libraryVersion,
  bind:
    (rpc: RpcClient) =>
    (
      { kind, path, revision, source_id }: Entry["ref"] & { reload?: number },
      options?: CallOptions,
    ) =>
      createLibraryClient(rpc).catalog.inspect(
        { kind, path, revision, source_id: sourceId(source_id) },
        options,
      ),
};
export const threadEnvironment = {
  method: "core.thread.environment",
  version: "1.13.0",
  bind:
    (rpc: RpcClient) =>
    (
      { id }: { id: string; reload?: number; activity?: string },
      options?: CallOptions,
    ) =>
      createCoreClient(rpc).core.thread.environment({ id }, options),
};
export const threadConfigure = {
  method: "core.thread.configure",
  version: "1.13.0",
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.thread.configure,
};
export const imageFromThread = {
  method: "library.image.from-thread",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).image.fromThread,
};
export const sourceAdd = {
  method: "library.source.add",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).source.add,
};
export const sourceRefresh = {
  method: "library.source.refresh",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).source.refresh,
};
export const sourceRemove = {
  method: "library.source.remove",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).source.remove,
};
export const librarySave = {
  method: "library.catalog.save",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).catalog.save,
};
export const libraryCopy = {
  method: "library.catalog.copy",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).catalog.copy,
};
export const libraryCommit = {
  method: "library.catalog.commit",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).catalog.commit,
};
export const libraryPush = {
  method: "library.catalog.push",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).catalog.push,
};
export const operationStart = {
  method: "daemon.operation.start",
  version: "1.13.0",
  bind: (rpc: RpcClient) => createCoreClient(rpc).daemon.operation.start,
};
export const operationInspect = {
  method: "daemon.operation.inspect",
  version: "1.13.0",
  bind: (rpc: RpcClient) => createCoreClient(rpc).daemon.operation.inspect,
};

// Restrict discovery to composer resources so opening a picker never resolves image builds.
export const composerList = {
  ...libraryList,
  bind:
    (rpc: RpcClient) =>
    async (
      p: { cwd: string; harness: string; reload: number },
      options?: CallOptions,
    ) => {
      const list = libraryList.bind(rpc);
      const [skills, mcp, prompts] = await Promise.all(
        ["skill", "mcp", "prompt"].map((kind) => list({ ...p, kind }, options)),
      );
      return {
        sources: skills.sources,
        entries: [...skills.entries, ...mcp.entries, ...prompts.entries],
        issues: [
          ...new Map(
            [...skills.issues, ...mcp.issues, ...prompts.issues].map((i) => [
              i.source_id,
              i,
            ]),
          ).values(),
        ],
      };
    },
};
export const threadList = {
  method: "core.thread.list",
  version: "1.13.0",
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.thread.list,
};
export const threadCreate = {
  method: "core.thread.create",
  version: "1.13.0",
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.thread.create,
};
export const imageInspect = {
  method: "core.image.inspect",
  version: "1.13.0",
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.image.inspect,
};

export const promptShow = {
  method: "library.prompt.show",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createLibraryClient(rpc).prompt.show,
};
