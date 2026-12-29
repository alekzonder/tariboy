import { useLayoutEffect, useRef, useState } from "react";
import { compatible } from "@tariboy/client";
import { useConnection } from "@tariboy/ui-sdk";
import { uploadError, type useFiles } from "../attachments";

export function useAgentUploads(serverId: string) {
  return compatible(useConnection(serverId).apis?.core, "1.17.0");
}

type Write = (
  prompt: string,
  batchId?: string,
) => Promise<boolean | undefined> | undefined;

export function useStartUpload({
  files,
  name,
  cwd,
  target,
  blocked,
}: {
  files: ReturnType<typeof useFiles>;
  name: string;
  cwd: string;
  target: string;
  blocked: boolean;
}) {
  const pending = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, fail] = useState<string>();
  const selected = files.files;

  // Consent is for this draft and launch only, even if the user later switches back.
  useLayoutEffect(() => {
    fail(undefined);
    return () => pending.current?.abort();
  }, [target, name, cwd, blocked, selected]);
  async function send(prompt: string, write: Write) {
    if (blocked || files.blocked || pending.current) return;
    if (!selected.length) return write(prompt);
    if (!files.api || files.unavailable) return;
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    fail(undefined);
    try {
      const batch = await files.api
        .upload("agent/" + name, cwd, selected, controller.signal)
        .catch((e) => {
          if (!controller.signal.aborted) fail(uploadError(e));
        });
      if (!batch || controller.signal.aborted) return;
      const ok = await write(
        [prompt, batch.suffix].filter(Boolean).join("\n\n"),
        batch.batch_id,
      );
      if (ok) files.change([]);
      return ok;
    } finally {
      pending.current = null;
      setBusy(false);
    }
  }
  return { busy, error, send };
}
