import { CompatibilityError, RpcError } from "@tariboy/client";
import { usePreference } from "@tariboy/ui-sdk";

export function useDraft(serverId: string, threadId: string) {
  return usePreference("draft/" + threadId, "", {
    scope: "server",
    serverId,
    draft: true,
  });
}

export function useEnvironmentDraft(serverId: string, draftKey: string) {
  return usePreference("environment/" + draftKey, "", {
    scope: "server",
    serverId,
    draft: true,
  });
}

export function rejected(error: unknown) {
  if (error instanceof CompatibilityError) return true;
  if (error instanceof RangeError)
    return error.message === "Too many pending calls";
  if (!(error instanceof RpcError)) return false;
  const data = error.data;
  const diagnostic =
    data && typeof data === "object" && "error" in data
      ? data.error
      : undefined;
  const code =
    diagnostic && typeof diagnostic === "object" && "code" in diagnostic
      ? diagnostic.code
      : undefined;
  return (
    code === "library.rejected" ||
    code === "thread.busy" ||
    code === "thread.lost" ||
    code === "proxy.route" ||
    code === "proxy.lease" ||
    [-32601, -32602, -32003, -32005].includes(error.code) ||
    [
      "Session busy",
      "harness rejected request",
      "invalid session configuration or input",
      "unsupported harness operation or setting",
    ].includes(error.message)
  );
}
