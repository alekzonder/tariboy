import { useReducer } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { ConnectionError, RpcError, HttpError } from "@tariboy/client";
import {
  DataProvider,
  WorkspaceProvider,
  type DataHost,
  type ThreadAttachments,
} from "@tariboy/ui-sdk";
import { Thread } from "./conversation";

afterEach(cleanup);

const batch_id = "attachment_12345678-1234-4234-8123-123456789abc";
const suffix = "Attachments (" + batch_id + ')\n- "trace.log" → "/data/01.log"';
const batch = {
  batch_id,
  suffix,
  expires_at: "2099-01-01T00:00:00Z",
  files: [{ name: "trace.log", size: 0, path: "/data/01.log" }],
};
const file = new File([], "trace.log");
const button = (name: string) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
function attach() {
  fireEvent.change(screen.getByLabelText("Choose files"), {
    target: { files: [file] },
  });
}

function setup(compatible = true, cached = true, loading = false) {
  const values = new Map<string, unknown>();
  const thread = {
    id: "42",
    status: "ready",
    harness: "codex",
    cwd: "/work",
    run_id: "run",
    request_id: "",
    session_id: "session",
    history: "supported",
    updated_at: "",
  };
  const upload = vi.fn<ThreadAttachments["upload"]>(async () => batch);
  const info = vi.fn(async () => ({ batches: [batch] }));
  const send = vi.fn(async (params: { client_request_id: string }) => ({
    client_request_id: params.client_request_id,
  }));
  const rpc = {
    watchThread: async () => async () => {},
    call: async (method: string, params: { client_request_id: string }) =>
      method === "core.thread.get"
        ? thread
        : method === "core.thread.send"
          ? send(params)
          : [],
  };
  let stale = false;
  let rejected = false;
  function App({ serverId }: { serverId: string }) {
    const [, update] = useReducer((x: number) => x + 1, 0);
    const data = {
      servers: () => [{ id: serverId, name: "Studio " + serverId }],
      connection: () => ({
        status: stale ? "offline" : "connected",
        profileId: serverId,
        apis: { core: "1.9.0" },
      }),
      rpc: () => rpc,
      threadAttachments: () => (compatible ? { upload, info } : undefined),
      useWatches: () => [
        loading
          ? { isLoading: true }
          : rejected
            ? { error: new RpcError(-32000, "gone") }
            : { data: stale && !cached ? undefined : { ...thread }, stale },
      ],
      useRead: () => ({}),
      useMutation: () => ({}),
      usePreference: (
        _owner: string,
        key: string,
        initial: unknown,
        options: { draft?: true },
      ) => {
        const name = serverId + (options.draft ? "saved/" : "memory/") + key;
        return [
          values.get(name) ?? initial,
          (value: unknown) => {
            values.set(name, value);
            update();
          },
        ];
      },
    } as unknown as DataHost;
    return (
      <WorkspaceProvider
        value={{
          workspace: {
            workspaceId: "demo",
            screen: "core.thread",
            serverId,
            params: { id: "42" },
          },
          navigation: { href: () => "#", open: vi.fn() },
          slot: () => null,
        }}
      >
        <DataProvider value={data}>
          <Thread />
        </DataProvider>
      </WorkspaceProvider>
    );
  }
  const view = render(<App serverId="A" />);
  async function open(id = "A") {
    view.rerender(<App serverId={id} />);
    await waitFor(() =>
      expect(
        screen.queryByRole("status", { name: "Loading conversation…" }),
      ).toBeNull(),
    );
  }
  return {
    open,
    send,
    upload,
    thread,
    values,
    info,
    reject() {
      rejected = true;
      return open();
    },
    setStale(value: boolean) {
      stale = value;
      return open();
    },
  };
}

test("cancels on request and on same-ID server switch, ignoring late responses", async () => {
  const { open, upload, send } = setup();
  await open();
  attach();
  const pending = Promise.withResolvers<typeof batch>();
  upload.mockImplementation(() => pending.promise);
  fireEvent.click(button("Send"));
  expect(
    screen.getByText("Uploading 1 file to Studio A…").closest(".messages"),
  ).toBeTruthy();
  fireEvent.click(button("Cancel upload"));
  expect(screen.queryByText(/Uploading 1 file/)).toBeNull();
  expect(upload.mock.calls[0][3].aborted).toBe(true);
  fireEvent.click(button("Send"));
  await open("B");
  expect(upload.mock.calls[1][3].aborted).toBe(true);
  expect(screen.queryByText("trace.log")).toBeNull();
  await act(async () => pending.resolve(batch));
  await open();
  expect(button("Remove trace.log")).toBeTruthy();
  expect(send).not.toHaveBeenCalled();
});

test("retries upload, retries rejected send without uploading, then preserves unknown delivery", async () => {
  const { open, upload, send } = setup();
  await open();
  attach();
  upload.mockRejectedValueOnce(new Error("quota exceeded"));
  send
    .mockRejectedValueOnce(new RpcError(-32000, "Session busy"))
    .mockRejectedValueOnce(new ConnectionError("lost"));
  fireEvent.click(button("Send"));
  fireEvent.click(await screen.findByText("Retry upload and send"));
  fireEvent.click(await screen.findByText("Retry"));
  await screen.findByText(/Delivery status unknown/);
  expect(upload).toHaveBeenCalledTimes(2);
  expect(send).toHaveBeenCalledTimes(2);
  expect(send.mock.calls[0][0]).toMatchObject({
    attachment_batch_id: batch_id,
    text: suffix,
  });
  expect(send.mock.calls[1][0].client_request_id).not.toBe(
    send.mock.calls[0][0].client_request_id,
  );
  expect(screen.queryByText("Retry")).toBeNull();
  fireEvent.click(button("Edit"));
  expect(button("Remove trace.log")).toBeTruthy();
  expect(screen.getByLabelText<HTMLTextAreaElement>("Message").value).toBe("");
});

test("reload requires explicit resolution of lost files before sending text", async () => {
  const { open, values } = setup();
  await open();
  attach();
  fireEvent.change(screen.getByLabelText("Message"), {
    target: { value: "review" },
  });
  await open("B");
  for (const key of values.keys())
    if (key.includes("memory/")) values.delete(key);
  expect(JSON.stringify([...values.values()])).not.toContain("trace.log");
  await open();
  expect(button("Select files again")).toBeTruthy();
  expect(button("Send").disabled).toBe(true);
  fireEvent.click(button("Remove attachments"));
  expect(button("Send").disabled).toBe(false);
});

test.each(["", "turn"])(
  "review after a turn changes during upload from %s",
  async (request_id) => {
    const { open, upload, thread, send } = setup();
    thread.request_id = request_id;
    await open();
    attach();
    const pending = Promise.withResolvers<typeof batch>();
    upload.mockImplementation(() => pending.promise);
    fireEvent.click(button("Send"));
    thread.request_id = request_id ? "" : "next";
    await open();
    await act(async () => pending.resolve(batch));
    expect(screen.getByText(/Activity changed/)).toBeTruthy();
    expect(send).not.toHaveBeenCalled();
    expect(button("Remove trace.log")).toBeTruthy();
  },
);

test("steers the observed turn and verifies the final block before showing a path", async () => {
  const { open, thread, send, info } = setup();
  thread.request_id = "turn";
  await open();
  attach();
  fireEvent.change(screen.getByLabelText("Message"), {
    target: { value: "review" },
  });
  fireEvent.click(button("Send"));
  await screen.findByText("review");
  expect(send.mock.calls[0][0]).toMatchObject({
    text: "review\n\n" + suffix,
    run_id: "run",
    request_id: "turn",
  });
  expect(info).toHaveBeenCalledWith("42", [batch_id]);
  fireEvent.click(await screen.findByText("trace.log"));
  expect(screen.getByText("/data/01.log")).toBeTruthy();
});

test("upload quota is actionable and an expired batch is uploaded again", async () => {
  const { open, send, upload } = setup();
  await open();
  attach();
  upload.mockRejectedValueOnce(new HttpError(507));
  send.mockRejectedValueOnce(
    new RpcError(
      -32602,
      "Attachment unavailable or expired. Upload the files again.",
    ),
  );
  fireEvent.click(button("Send"));
  await screen.findByText(/storage is full/);
  fireEvent.click(button("Retry upload and send"));
  fireEvent.click(await screen.findByText("Retry"));
  await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
  expect(upload).toHaveBeenCalledTimes(3);
});

test("incompatible servers explain pasted files but can still send text", async () => {
  const { open, send } = setup(false);
  await open();
  const input = screen.getByLabelText("Message");
  expect(screen.queryByRole("button", { name: "Attach files" })).toBeNull();
  fireEvent.paste(input, { clipboardData: { files: [file] } });
  expect(screen.getByText(/Attachments are unavailable/)).toBeTruthy();
  fireEvent.change(input, { target: { value: "review" } });
  fireEvent.click(button("Send"));
  await waitFor(() => expect(send).toHaveBeenCalledOnce());
  expect(send.mock.calls[0][0]).not.toHaveProperty("attachment_batch_id");
});

test("paste and drop keep duplicates and preserve the selection on invalid input", async () => {
  const { open, upload } = setup();
  await open();
  fireEvent.paste(screen.getByLabelText("Message"), {
    clipboardData: { files: [file] },
  });
  const large = new File([], "large.log");
  Object.defineProperty(large, "size", { value: 25 * 1048576 + 1 });
  fireEvent.drop(screen.getByRole("region", { name: "Conversation" }), {
    dataTransfer: { types: ["Files"], files: [file, large] },
  });
  expect(screen.getByText(/large.log exceeds 25 MiB/)).toBeTruthy();
  expect(button("Remove 2. trace.log")).toBeTruthy();
  fireEvent.click(button("Send"));
  await waitFor(() => expect(upload.mock.calls[0][2]).toEqual([file, file]));
});

test.each([true, false])(
  "losing live updates requires a fresh Send when upload finishes offline = %s",
  async (offline) => {
    const { open, upload, send, setStale } = setup();
    await open();
    attach();
    const pending = Promise.withResolvers<typeof batch>();
    upload.mockImplementation(() => pending.promise);
    fireEvent.click(button("Send"));
    await setStale(true);
    expect(upload.mock.calls[0][3].aborted).toBe(false);
    const input = screen.getByLabelText<HTMLTextAreaElement>("Message");
    expect(input.disabled).toBe(false);
    fireEvent.change(input, { target: { value: "changed" } });
    if (!offline) await setStale(false);
    await act(async () => pending.resolve(batch));
    expect(screen.getByText("Files uploaded. Review and send.")).toBeTruthy();
    if (offline) await setStale(false);
    expect(send).not.toHaveBeenCalled();
    fireEvent.click(button("Send"));
    expect(send.mock.calls[0][0]).toMatchObject({
      text: "changed\n\n" + suffix,
      attachment_batch_id: batch_id,
    });
    expect(upload).toHaveBeenCalledOnce();
  },
);

test("keeps a local draft accessible without a cached conversation", async () => {
  const { open, setStale, send } = setup(true, false);
  await open();
  await setStale(true);
  await open("B");
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "local draft" } });
  expect(button("Send").disabled).toBe(true);
  await setStale(false);
  await open("B");
  expect(screen.getByLabelText<HTMLTextAreaElement>("Message").value).toBe(
    "local draft",
  );
  expect(send).not.toHaveBeenCalled();
});

test("warns when a different turn arrives after an interrupted upload", async () => {
  const { open, upload, thread, send, setStale } = setup();
  await open();
  attach();
  const pending = Promise.withResolvers<typeof batch>();
  upload.mockImplementation(() => pending.promise);
  fireEvent.click(button("Send"));
  await setStale(true);
  await act(async () => pending.resolve(batch));
  thread.request_id = "another";
  await setStale(false);
  expect(screen.getByText(/Activity changed/)).toBeTruthy();
  expect(send).not.toHaveBeenCalled();
});

test("a cancelling session cannot send on upload completion", async () => {
  const { open, upload, thread, send } = setup();
  await open();
  attach();
  const pending = Promise.withResolvers<typeof batch>();
  upload.mockImplementation(() => pending.promise);
  fireEvent.click(button("Send"));
  thread.status = "cancelling";
  await open();
  await act(async () => pending.resolve(batch));
  expect(send).not.toHaveBeenCalled();
  expect(button("Remove trace.log")).toBeTruthy();
});

test("a later disconnect cannot resurrect a rejected conversation", async () => {
  const { open, reject, setStale } = setup();
  await open();
  const conversation = () =>
    screen.queryByRole("region", { name: "Conversation" });
  expect(conversation()).toBeTruthy();
  await reject();
  expect(conversation()).toBeNull();
  await setStale(true);
  expect(conversation()).toBeNull();
});

test("initial navigation keeps the conversation loader and a disabled editor", () => {
  setup(true, true, true);
  expect(
    screen.getByRole("status", { name: "Loading conversation…" }),
  ).toBeTruthy();
  expect(
    screen.getByLabelText("Preparing message").hasAttribute("disabled"),
  ).toBe(true);
});

test("collapsing attachments preserves the total number of selected files", async () => {
  const { open } = setup();
  await open();
  fireEvent.change(screen.getByLabelText("Choose files"), {
    target: { files: [file, file, file] },
  });
  fireEvent.click(button("Show all 3 files"));
  expect(button("3 files · Show less")).toBeTruthy();
});
