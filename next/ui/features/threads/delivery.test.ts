import { createElement, useState } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { ConnectionError, RpcError } from "@tariboy/client";
import type {
  CoreThreadGetResult,
  CoreThreadSendResult,
} from "@tariboy/core-client";
import {
  useConversation,
  type ConversationSource,
} from "@tariboy/conversation";
import { ConversationView } from "./conversation";

afterEach(cleanup);

const thread: CoreThreadGetResult = {
  id: "42",
  harness: "codex",
  status: "ready",
  cwd: "/tmp",
  history: "supported",
  resume: "supported",
  created_at: "",
  updated_at: "",
  run_id: "run",
  session_id: "session",
};
function fixture() {
  const ack = Promise.withResolvers<CoreThreadSendResult>();
  const source = {
    watchEvents: vi.fn<ConversationSource["watchEvents"]>(
      async () => async () => {},
    ),
    history: vi.fn<ConversationSource["history"]>(async () => []),
    get: async () => thread,
    cancel: async () => ({}),
    send: vi.fn<ConversationSource["send"]>(() => ack.promise),
  };
  function App({ profileId }: { profileId: string }) {
    const model = useConversation(
      { serverId: "a", profileId, id: thread.id },
      source,
    );
    const [draft, setDraft] = useState("");
    return createElement(ConversationView, {
      model,
      draft,
      setDraft,
      server: "Studio",
      thread,
      cancel: vi.fn(),
    });
  }
  async function open(profileId = "alice") {
    const view = render(createElement(App, { profileId }));
    await waitFor(() =>
      expect(
        screen.queryByRole("status", { name: "Loading conversation…" }),
      ).toBeNull(),
    );
    return view;
  }
  function type(value: string) {
    fireEvent.change(screen.getByLabelText("Message"), { target: { value } });
  }
  function submit() {
    type("first");
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    expect(screen.getByDisplayValue("")).toBeTruthy();
    return source.send.mock.lastCall![0].client_request_id;
  }
  function user(client_request_id?: string) {
    act(() =>
      source.watchEvents.mock.lastCall![1]({
        id: thread.id,
        run_id: "run",
        seq: BigInt(1),
        gap: false,
        events: [
          {
            Kind: "user",
            Text: "first",
            client_request_id,
            ItemID: "u",
            SessionID: "session",
            RequestID: "native",
            Seq: BigInt(1),
            Choices: null,
            PermissionID: "",
            Status: "",
          },
        ],
      }),
    );
  }
  return { open, source, ack, user, submit, type };
}

test.each([true, false])("ackAfterTyping, ACK first = %s", async (ackFirst) => {
  const { open, ack, user, submit, type } = fixture();
  await open();
  const client_request_id = submit();
  type("next draft");
  if (!ackFirst) user(client_request_id);
  await act(async () => ack.resolve({ client_request_id }));
  if (ackFirst) user(client_request_id);
  const items = screen.getAllByText("first");
  expect(items).toHaveLength(1);
  expect(client_request_id).toBeTruthy();
  expect(screen.getByDisplayValue("next draft")).toBeTruthy();
});

test("disconnectAfterWrite resolves an unknown send from replay after switching profiles", async () => {
  const { open, ack, user, submit, source } = fixture();
  const first = await open();
  const id = submit();
  first.unmount();
  const other = await open("bob");
  await act(async () => ack.reject(new ConnectionError("lost")));
  expect(screen.queryByText("first")).toBeNull();
  other.unmount();
  await open();
  expect(screen.getByText(/Delivery status unknown/)).toBeTruthy();
  user(id);
  expect(screen.queryByText(/Delivery status unknown/)).toBeNull();
  expect(screen.getAllByText("first")).toHaveLength(1);
  expect(source.send).toHaveBeenCalledOnce();
});

test("an early event confirms delivery and a lost ACK cannot fail the next send", async () => {
  const { open, ack, user, submit, source } = fixture();
  await open();
  const first = submit();
  user(first);
  expect(screen.queryByText("Sending…")).toBeNull();
  const next = Promise.withResolvers<CoreThreadSendResult>();
  source.send.mockImplementationOnce(() => next.promise);
  const second = submit();
  await act(async () => ack.reject(new ConnectionError("lost")));
  expect(screen.getByText("Sending…")).toBeTruthy();
  expect(second).not.toBe(first);
  await act(async () => next.resolve({ client_request_id: second }));
  expect(screen.getAllByText("first")).toHaveLength(2);
});

test("Retry uses a new ID and a mismatched reply does not confirm it", async () => {
  const { open, ack, submit, source, type } = fixture();
  await open();
  const first = submit();
  type("later");
  await act(async () => ack.reject(new RpcError(-32000, "Session busy")));
  source.send.mockResolvedValueOnce({ client_request_id: first });
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await screen.findByText(/Delivery status unknown/);
  expect(source.send.mock.lastCall![0].client_request_id).not.toBe(first);
  expect(screen.getByDisplayValue("later")).toBeTruthy();
});
