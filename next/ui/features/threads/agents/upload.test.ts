import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import type { UploadThreadAttachmentsResult } from "@tariboy/ui-sdk";
import { useStartUpload } from "./upload";

afterEach(cleanup);

function setup() {
  const batch = {
    batch_id: "batch",
    suffix: "Attachments (batch)",
    expires_at: "2099-01-01",
    files: [],
  };
  const pending = Promise.withResolvers<UploadThreadAttachmentsResult>();
  const files = {
    api: {
      upload: vi.fn(() => pending.promise),
      info: async () => ({ batches: [] }),
    },
    files: [new File(["data"], "test.txt")],
    change: vi.fn(),
    server: "Studio",
    unavailable: undefined,
    missing: 0,
    blocked: false,
  };
  const view = renderHook(
    (target: string) =>
      useStartUpload({
        files,
        name: "worker",
        cwd: "/repo",
        target,
        blocked: false,
      }),
    { initialProps: "first" },
  );
  return {
    ...view,
    files,
    release: () => pending.resolve(batch),
    write: vi.fn(async () => true),
  };
}

test("a change of target invalidates pending file delivery even when returning to the same draft", async () => {
  const { result, rerender, release, write, files } = setup();
  let sent: Promise<boolean | undefined>;
  act(() => {
    sent = result.current.send("task", write);
  });
  rerender("other");
  rerender("first");
  await act(async () => {
    release();
    await sent;
  });
  expect(write).not.toHaveBeenCalled();
  expect(files.change).not.toHaveBeenCalled();
  expect(result.current.busy).toBe(false);
});

test("submit a batch once and clear the selection only on acceptance", async () => {
  const { result, release, write, files } = setup();
  write.mockResolvedValueOnce(false);
  await act(async () => {
    const first = result.current.send("task", write);
    await result.current.send("again", write);
    release();
    await first;
  });
  expect(write).toHaveBeenCalledTimes(1);
  expect(write).toHaveBeenCalledWith("task\n\nAttachments (batch)", "batch");
  expect(files.change).not.toHaveBeenCalled();
  await act(async () => {
    await result.current.send("", write);
  });
  expect(files.api.upload).toHaveBeenCalledWith(
    "agent/worker",
    "/repo",
    files.files,
    expect.any(AbortSignal),
  );
  expect(write).toHaveBeenLastCalledWith("Attachments (batch)", "batch");
  expect(files.change).toHaveBeenCalledWith([]);
});
