import {
  createCoreClient,
  type CoreLibraryListParams,
  type CoreLibraryListResult,
  type CoreLibrarySaveResult,
} from "@tariboy/core-client";
import type { RpcClient, CallOptions } from "@tariboy/client";

export type Entry = CoreLibrarySaveResult;
export type Source = NonNullable<CoreLibraryListResult["sources"]>[number];
export type Done = (entry: Entry, message?: string) => void;
export const libraryVersion = "1.13.0";

export function sameResource(a: Entry, b: Entry) {
  return (
    a.ref.source_id === b.ref.source_id &&
    a.ref.kind === b.ref.kind &&
    a.ref.path === b.ref.path &&
    a.ref.revision === b.ref.revision
  );
}

export const libraryList = {
  method: "core.library.list",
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
      }: CoreLibraryListParams & { reload?: number },
      options?: CallOptions,
    ) => {
      const { list } = createCoreClient(rpc).core.library;
      const entries: Entry[] = [];
      const issues = new Map<
        string,
        NonNullable<CoreLibraryListResult["issues"]>[number]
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
  method: "core.library.inspect",
  version: libraryVersion,
  bind:
    (rpc: RpcClient) =>
    (
      { kind, path, revision, source_id }: Entry["ref"] & { reload?: number },
      options?: CallOptions,
    ) =>
      createCoreClient(rpc).core.library.inspect(
        { kind, path, revision, source_id },
        options,
      ),
};
export const threadEnvironment = {
  method: "core.thread.environment",
  version: libraryVersion,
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
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.thread.configure,
};
export const imageFromThread = {
  method: "core.library.image.fromThread",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.image.fromThread,
};
export const sourceAdd = {
  method: "core.library.source.add",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.source.add,
};
export const sourceRefresh = {
  method: "core.library.source.refresh",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.source.refresh,
};
export const sourceRemove = {
  method: "core.library.source.remove",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.source.remove,
};
export const librarySave = {
  method: "core.library.save",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.save,
};
export const libraryCopy = {
  method: "core.library.copy",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.copy,
};
export const libraryCommit = {
  method: "core.library.commit",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.commit,
};
export const libraryPush = {
  method: "core.library.push",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).core.library.push,
};
export const operationStart = {
  method: "daemon.operation.start",
  version: libraryVersion,
  bind: (rpc: RpcClient) => createCoreClient(rpc).daemon.operation.start,
};
export const operationInspect = {
  method: "daemon.operation.inspect",
  version: libraryVersion,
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
      const [skills, mcp] = await Promise.all(
        ["skill", "mcp"].map((kind) => list({ ...p, kind }, options)),
      );
      return {
        sources: skills.sources,
        entries: [...skills.entries, ...mcp.entries],
        issues: [
          ...new Map(
            [...skills.issues, ...mcp.issues].map((i) => [i.source_id, i]),
          ).values(),
        ],
      };
    },
};
