import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  useThreadAttachments,
  usePreference,
  type ThreadAttachments,
  type UploadThreadAttachmentsResult as Batch,
} from "@tariboy/ui-sdk";
import { HttpError, RpcError } from "@tariboy/client";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import type { ConversationItem, useConversation } from "@tariboy/conversation";

export type FirstAttachments = { files: File[]; cwd: string };

export function useFiles(
  serverId: string,
  server: string,
  key: string,
  cwd: string,
  allowDefaultDirectory = false,
) {
  const api = useThreadAttachments(serverId);
  const scope = { scope: "server", serverId } as const;
  const [files, select] = usePreference<File[]>("files/" + key, [], scope);
  const [count, save, loading] = usePreference("missing/" + key, "", {
    ...scope,
    draft: true,
  });
  const unavailable =
    !cwd && !allowDefaultDirectory
      ? "Select a directory before attaching files."
      : !api
        ? "Attachments are unavailable on this server."
        : undefined;
  const missing = files.length ? 0 : Number(count);
  function change(next: File[]) {
    select(next);
    save(next.length ? String(next.length) : "");
  }
  return {
    api,
    files,
    missing,
    change,
    server,
    unavailable,
    blocked: !!(loading || missing || (files.length && unavailable)),
  };
}

type Model = ReturnType<typeof useConversation>;
type Delivery = NonNullable<Model["delivery"]>;
type Files = ReturnType<typeof useFiles>;

export function uploadError(error: unknown) {
  if (error instanceof HttpError) {
    switch (error.status) {
      case 400:
        return "Check the file names and try again.";
      case 404:
        return "This thread is no longer available.";
      case 409:
        return "The upload target changed. Check the server and directory.";
      case 413:
        return "Files exceed the server’s upload limit.";
      case 429:
        return "Another upload is in progress. Try again shortly.";
      case 507:
        return "Attachment storage is full on this server.";
    }
  }
  return error instanceof Error ? error.message : "Could not upload files.";
}

export function useUpload(
  thread: CoreThreadGetResult,
  model: Model,
  selection: Files | undefined,
  blocked: boolean,
  setDraft: (text: string) => void,
  paused: boolean,
) {
  const [uploading, start] = useState<AbortController>();
  const [ready, remember] = useState<Delivery["attachments"]>();
  const [interrupted, interrupt] = useState(false);
  const needsReview = useRef(false);
  const [error, fail] = useState("");
  const [review, warn] = useState(false);
  const pending = useRef<AbortController | null>(null);
  const available = !!selection?.api && !blocked;
  useLayoutEffect(() => {
    if (!pending.current) return;
    if (paused) {
      needsReview.current = true;
      interrupt(true);
    } else if (!available && !needsReview.current) cancel();
  }, [paused, available]);
  // A turn that starts and finishes before upload completes still invalidates consent.
  useLayoutEffect(() => {
    if (pending.current || ready) {
      if (pending.current && !needsReview.current) cancel();
      warn(true);
    }
  }, [thread.run_id, thread.request_id]);
  useLayoutEffect(
    () => () => {
      pending.current?.abort();
      pending.current = null;
    },
    [],
  );
  function cancel() {
    pending.current?.abort();
    pending.current = null;
    start(undefined);
  }
  function change(files: File[]) {
    fail("");
    warn(false);
    remember(undefined);
    selection?.change(files);
  }
  async function send(
    text: string,
    files: File[],
    retry?: Delivery,
    resources?: Delivery["resources"],
  ) {
    if (!available || !selection?.api || pending.current || !files.length)
      return;
    fail("");
    warn(false);
    let batch =
      ready?.files === files
        ? ready.batch
        : retry?.error instanceof RpcError && retry.error.code === -32602
          ? undefined
          : retry?.attachments?.batch;
    remember(undefined);
    if (!batch || Date.parse(batch.expires_at) <= Date.now()) {
      interrupt(false);
      needsReview.current = false;
      const controller = new AbortController();
      pending.current = controller;
      start(controller);
      try {
        batch = await selection.api.upload(
          thread.id,
          thread.cwd,
          files,
          controller.signal,
        );
      } catch (e) {
        if (!controller.signal.aborted) fail(uploadError(e));
        return;
      } finally {
        if (pending.current === controller) {
          pending.current = null;
          start(undefined);
        }
      }
      if (controller.signal.aborted) return;
      if (needsReview.current) {
        remember({ batch, files, cwd: thread.cwd });
        return;
      }
    }
    const sent = model.send(
      text,
      { batch, files, cwd: thread.cwd },
      model.activeTurn,
      resources,
    );
    if (resources && !(await sent)) {
      remember({ batch, files, cwd: thread.cwd });
      return;
    }

    if (!retry) {
      setDraft("");
      change([]);
    }
    return true;
  }
  return {
    uploading: !!uploading,
    interrupted,
    ready: !!ready,
    cancel,
    send,
    error,
    review,
    change,
  };
}

function candidate(item: ConversationItem) {
  if (item.Kind !== "user") return;
  const boundary = item.Text.lastIndexOf("\n\n");
  const block = boundary === -1 ? item.Text : item.Text.slice(boundary + 2);
  return /^Attachments \((attachment_[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})\)\n/.exec(
    block,
  )?.[1];
}

export function useBatches(
  api: ThreadAttachments | undefined,
  id: string,
  items: Map<string, ConversationItem>,
) {
  const [confirmed, set] = useState(new Map<string, Batch>());
  const ids = new Set<string>();
  for (const item of items.values()) {
    const key = candidate(item);
    if (key && !confirmed.has(key)) ids.add(key);
  }
  const query = [...ids].join(",");
  const enabled = !!api;
  useEffect(() => {
    if (!query || !api) return;
    let active = true;
    async function read(client: ThreadAttachments) {
      const pending = query.split(",");
      const result = new Map<string, Batch>();
      while (active && pending.length) {
        const { batches } = await client.info(id, pending.splice(0, 20));
        for (const batch of batches) result.set(batch.batch_id, batch);
      }
      if (active && result.size)
        set((previous) => new Map([...previous, ...result]));
    }
    void read(api).catch(() => {}); // Keep the original text if metadata is unavailable.
    return () => {
      active = false;
    };
  }, [query, id, enabled]);
  return enabled ? confirmed : undefined;
}

export function confirmedBatch(
  item: ConversationItem,
  batches?: Map<string, Batch>,
) {
  const key = candidate(item);
  const batch = key && batches?.get(key);
  if (
    batch &&
    (item.Text === batch.suffix || item.Text.endsWith("\n\n" + batch.suffix))
  )
    return batch;
}
