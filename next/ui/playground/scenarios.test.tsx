import { expect, test, vi, afterEach } from "vitest";
import {
  act,
  cleanup,
  render,
  screen,
  fireEvent,
  within,
  waitFor,
} from "@testing-library/react";
import { createCoreClient } from "@tariboy/core-client";
import { createScenario } from "./scenarios";
import { Playground } from "./controls";

function preview(id: string) {
  history.replaceState(null, "", "/playground?scenario=" + id);
  return render(<Playground />);
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

test("resetWithoutNetwork", async () => {
  const network = vi.fn();
  vi.stubGlobal("fetch", network);
  vi.stubGlobal("WebSocket", network);
  preview("multiple-servers");
  const rows = () =>
    within(document.querySelector(".canvas")!).getAllByRole("link", {
      name: /Review release notes/,
    });
  await screen.findByLabelText("Filter threads");
  expect(rows()).toHaveLength(2);
  fireEvent.click(screen.getByText("Disconnect B"));
  expect(rows()).toHaveLength(2);
  expect(rows()[0].textContent).toContain("Studio A");
  fireEvent.click(screen.getByText("Reset"));
  await screen.findByLabelText("Filter threads");
  expect(rows()).toHaveLength(2);
  expect(network).not.toHaveBeenCalled();
});

test.each([
  ["connection-loss", /Studio B.*unavailable/i],
  ["incompatible-api", /Studio B.*incompatible/i],
] as const)("partial results for %s", async (initial, message) => {
  preview(initial);
  await screen.findByLabelText("Filter threads");
  expect(screen.getByRole("alert").textContent).toMatch(message);
});

test("events, cancellation, isolated IDs and reset with a reply in progress", async () => {
  vi.useFakeTimers();
  const scenario = createScenario("multiple-servers");
  const a = createCoreClient(scenario.client("A")).core.thread;
  const b = createCoreClient(scenario.client("B")).core.thread;
  const list = vi.fn(),
    stream = vi.fn();
  await b.list.watch({}, list, (e) => expect.fail(e.message));
  const { id } = await b.create({
    title: "Inspect",
    harness: "codex",
    cwd: "/work",
  });
  expect(list.mock.lastCall?.[0]).toHaveLength(2);
  expect(await a.list({})).toHaveLength(1);
  await b.watchEvents({ id }, stream, (e) => expect.fail(e.message));
  await b.send({ id, text: "Inspect changes" });
  await expect(b.send({ id, text: "Follow-up" })).rejects.toThrow(
    "Session busy",
  );
  const { run_id, request_id } = await b.get({ id });
  await b.cancel({ id, run_id, request_id });
  expect((await b.get({ id })).status).toBe("ready");
  await b.send({ id, text: "Check again" });
  vi.runAllTimers();
  expect(
    stream.mock.calls.flatMap(([batch]) => batch.events).map((e) => e.Kind),
  ).toEqual(expect.arrayContaining(["delta", "tool", "result"]));
  expect((await b.get({ id })).status).toBe("ready");
  await b.send({ id, text: "Last turn" });
  scenario.reset();
  expect(vi.getTimerCount()).toBe(0);
  stream.mockClear();
  list.mockClear();
  const fresh = createCoreClient(scenario.client("B")).core.thread;
  expect(await fresh.list({})).toHaveLength(1);
  await fresh.create({ cwd: "/tmp", harness: "codex" });
  expect(list).not.toHaveBeenCalled();
  expect(stream).not.toHaveBeenCalled();
});

test("filter the same 50 IDs across two servers, then switch to an empty workspace", async () => {
  preview("hundred-threads");
  const input = await screen.findByLabelText("Filter threads");
  const rows = () => document.querySelectorAll('.canvas a[href*="/s/"]');
  expect(rows()).toHaveLength(100);
  fireEvent.change(input, { target: { value: "Checklist 50" } });
  expect(rows()).toHaveLength(2);
  fireEvent.change(screen.getByLabelText("Scenario"), {
    target: { value: "empty-workspace" },
  });
  await screen.findByText(
    "Add a server in Workspace settings to start a conversation.",
  );
  expect(rows()).toHaveLength(0);
});

test("permissions and refusals on send", async () => {
  const scenario = createScenario("permission-request");
  const thread = createCoreClient(scenario.client("A")).core.thread;
  const id = "1";
  const stop = await thread.watchEvents(
    { id },
    () => {},
    (e) => expect.fail(e.message),
  );
  await thread.send({ id, text: "Test" });
  const pending = await thread.get({ id });
  expect(pending.status).toBe("permission");
  expect(pending.permissions).toHaveLength(1);
  await stop();
  await thread.cancel({
    id,
    run_id: pending.run_id,
    request_id: pending.request_id,
  });
  expect((await thread.get({ id })).permissions).toBeUndefined();
  const refused = createCoreClient(createScenario("send-error").client("B"))
    .core.thread;
  await expect(refused.send({ id, text: "Test" })).rejects.toThrow(
    "harness rejected request",
  );
});

async function openB() {
  await screen.findByLabelText("Filter threads");
  const link = within(document.querySelector(".canvas")!).getByRole("link", {
    name: /Studio B/,
  });
  fireEvent.click(link);
  await screen.findByLabelText("Message");
  return link;
}

test("B keeps a draft through an outage and drops it on Reset", async () => {
  preview("multiple-servers");
  await openB();
  fireEvent.change(screen.getByLabelText("Message"), {
    target: { value: "Unsent draft" },
  });
  fireEvent.click(screen.getByText("Disconnect B"));
  await screen.findByRole("button", { name: /Retry now/ });
  const input = screen.getByLabelText("Message");
  expect(screen.getByDisplayValue("Unsent draft")).toBe(input);
  fireEvent.change(input, { target: { value: "Edited offline" } });
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Send" }).disabled,
  ).toBe(true);
  const links = screen.getAllByRole("link", { name: /Studio A/ });
  fireEvent.click(links[0]);
  await screen.findByLabelText("Message");
  fireEvent.click(screen.getAllByRole("link", { name: /Studio B/ })[0]);
  await screen.findByDisplayValue("Edited offline");
  fireEvent.click(screen.getByText("Reconnect B"));
  expect(
    (await screen.findByLabelText<HTMLTextAreaElement>("Message")).value,
  ).toBe("Edited offline");
  fireEvent.click(screen.getByText("Reset"));
  await openB();
  expect(screen.getByLabelText<HTMLTextAreaElement>("Message").value).toBe("");
});

test("scenario follows the thread link, Back, Forward and refresh", async () => {
  const app = preview("permission-request");
  const link = await openB();
  const url = "/w/default/s/B/threads/1?scenario=permission-request";
  expect(link.getAttribute("href")).toBe(url);
  expect(location.pathname + location.search).toBe(url);
  fireEvent.change(screen.getByLabelText("Scenario"), {
    target: { value: "send-error" },
  });
  await screen.findByLabelText("Filter threads");
  history.back();
  await screen.findByLabelText("Message");
  expect(screen.getByLabelText<HTMLSelectElement>("Scenario").value).toBe(
    "permission-request",
  );
  fireEvent.change(screen.getByLabelText("Message"), {
    target: { value: "Check permissions" },
  });
  fireEvent.click(await screen.findByRole("button", { name: "Send" }));
  await screen.findByText("Waiting for permission");
  history.forward();
  await screen.findByLabelText("Filter threads");
  expect(screen.getByLabelText<HTMLSelectElement>("Scenario").value).toBe(
    "send-error",
  );
  await openB();
  app.unmount();
  render(<Playground />);
  const input = await screen.findByLabelText("Message");
  fireEvent.change(input, { target: { value: "Test rejection" } });
  fireEvent.click(await screen.findByRole("button", { name: "Send" }));
  await screen.findByText(/Failed to send/);
});

test("readingPosition keeps disclosures and reading state through reconnect and recovers a gap", async () => {
  preview("reading-position");
  await openB();
  const feed = screen.getByRole("region", { name: "Conversation" });
  const step = (await screen.findByText("Review history · completed")).closest(
    "details",
  )!;
  step.open = true;
  fireEvent(step, new Event("toggle"));
  Object.defineProperties(feed, {
    scrollHeight: { value: 1600 },
    clientHeight: { value: 500 },
  });
  fireEvent.scroll(feed, { target: { scrollTop: 200 } });
  fireEvent.click(screen.getByText("Disconnect B"));
  await screen.findByRole("button", { name: /Retry now/ });
  fireEvent.click(screen.getByText("Reconnect B"));
  const restored = await screen.findByText("Review history · completed");
  expect(restored.closest("details")?.open).toBe(true);
  expect(screen.getByRole("region", { name: "Conversation" }).scrollTop).toBe(
    200,
  );
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "Show more" } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Recovered from native history.");
  expect(
    screen.getByRole("region", { name: "Conversation" }).textContent,
  ).toMatch(/Show more[\s\S]*Recovered from native history\./);
  expect(screen.getByRole("button", { name: "New activity" })).toBeTruthy();
});

test("readingPosition captures the DOM when navigation beats scroll and toggle events", async () => {
  preview("reading-position");
  await openB();
  const feed = screen.getByRole("region", { name: "Conversation" });
  const step = (await screen.findByText("Review history · completed")).closest(
    "details",
  )!;
  Object.defineProperties(feed, {
    scrollHeight: { value: 1600 },
    clientHeight: { value: 500 },
  });
  // Leave within the same task, before either browser notification is delivered.
  feed.scrollTop = 320;
  step.open = true;
  fireEvent.click(screen.getByText("Disconnect B"));
  await screen.findByRole("button", { name: /Retry now/ });
  fireEvent.click(screen.getByText("Reconnect B"));
  const restored = await screen.findByText("Review history · completed");
  expect
    .soft(screen.getByRole("region", { name: "Conversation" }).scrollTop)
    .toBe(320);
  expect(restored.closest("details")?.open).toBe(true);
});

test("lost reply on B is confirmed once on reconnect and preserves the next draft", async () => {
  const storage = vi.fn();
  vi.stubGlobal("indexedDB", { open: storage });
  preview("lost-reply");
  await openB();
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "Accepted on B" } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  fireEvent.change(input, { target: { value: "Draft for B" } });
  await screen.findByText(/Delivery status unknown/);
  fireEvent.click(screen.getByText("Disconnect B"));
  await screen.findByRole("button", { name: /Retry now/ });
  fireEvent.click(screen.getByText("Reconnect B"));
  await screen.findByDisplayValue("Draft for B");
  const timeline = screen.getByRole("region", { name: "Conversation" });
  await within(timeline).findByText("Accepted on B");
  await waitFor(() =>
    expect(screen.queryByText(/Delivery status unknown/)).toBeNull(),
  );
  expect(screen.getAllByText("Accepted on B")).toHaveLength(1);
  expect(storage).not.toHaveBeenCalled();
});

test("the permission notice follows card order and drops removed targets", async () => {
  let outside!: (target: HTMLElement) => void;
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      constructor(
        update: (entries: Partial<IntersectionObserverEntry>[]) => void,
      ) {
        outside = (target) =>
          act(() => update([{ target, isIntersecting: false }]));
      }
      observe() {}
      disconnect() {}
    },
  );
  preview("multiple-permissions");
  await openB();
  await screen.findByText("Review section 1.");
  const first = await screen.findByRole("region", { name: /Permission 1/ });
  const second = screen.getByRole("region", { name: /Permission 2/ });
  outside(second);
  outside(first);
  expect(
    screen.getByRole("button", { name: /Review read.*1 of 2.*CHANGELOG.md/ }),
  ).toBeTruthy();
  const delayed = outside;
  fireEvent.click(screen.getByRole("button", { name: "Deny once" }));
  await screen.findByLabelText("Attention center (3)");
  delayed(first);
  expect(screen.queryByRole("button", { name: /Review edit/ })).toBeNull();
  outside(second);
  const jump = screen.getByRole("button", { name: /Review edit.*1 of 1/ });
  second.scrollIntoView = vi.fn();
  fireEvent.click(jump);
  expect(document.activeElement).toBe(second);
});

test("two approvals on B keep A independent and preserve focus", async () => {
  preview("multiple-permissions");
  await openB();
  await screen.findByLabelText("Attention center (4)");
  fireEvent.click(screen.getByRole("button", { name: "Deny once" }));
  await screen.findByLabelText("Attention center (3)");
  expect(screen.queryByText("CHANGELOG.md")).toBeNull();
  fireEvent.click(
    screen.getByRole("button", { name: "Allow for this session" }),
  );
  await screen.findByLabelText("Attention center (2)");
  expect(screen.queryByText("Waiting for permission")).toBeNull();
  fireEvent.click(screen.getByLabelText("Attention center (2)"));
  fireEvent.click(screen.getByRole("tab", { name: "Recent" }));
  const recent = within(screen.getByRole("tabpanel"));
  expect(recent.getByText("Permission denied")).toBeTruthy();
  expect(recent.getByText("Permission granted")).toBeTruthy();
  expect(recent.queryByText("Permission required")).toBeNull();
  expect(recent.queryByText(/CHANGELOG|README/)).toBeNull();
  fireEvent.click(screen.getByLabelText("Close notifications"));
  history.back();
  await screen.findByLabelText("Filter threads");
  fireEvent.click(
    within(document.querySelector(".canvas")!).getByRole("link", {
      name: /Studio A/,
    }),
  );
  await screen.findByText("CHANGELOG.md");
  expect(
    screen.getByRole("button", { name: "Allow for this session" }),
  ).toBeTruthy();
});

test("rename, partial settings, unload and confirmed removal on B", async () => {
  preview("multiple-servers");
  await openB();
  const follow = (name: string) =>
    fireEvent.click(screen.getByRole("link", { name }));
  const click = (name: string) =>
    fireEvent.click(screen.getByRole("button", { name }));
  const change = (name: string, value: string) =>
    fireEvent.change(screen.getByLabelText(name), { target: { value } });
  follow("Rename thread");
  change("Title", "Check release");
  click("Rename thread");
  await screen.findByRole("heading", { name: "Check release" });
  follow("Thread settings");
  await screen.findByRole("option", { name: "Ask for approval" });
  expect(
    screen.getByRole<HTMLSelectElement>("combobox", { name: "Permissions" })
      .value,
  ).toBe("ask");
  change("Effort", "high");
  click("Save settings");
  await screen.findByLabelText("Message");
  expect(screen.getAllByText("high").length).toBeGreaterThan(0);
  change("Message", "Review");
  click("Send");
  await screen.findByText(/Ready to publish/, {}, { timeout: 3000 });
  follow("Unload thread");
  click("Unload thread");
  await screen.findByLabelText("Message");
  change("Message", "Draft");
  follow("Delete thread");
  expect(screen.getByText(/project files/i)).toBeTruthy();
  click("Confirm deletion");
  await screen.findByLabelText("Filter threads");
  const links = within(document.querySelector(".canvas")!).getAllByRole(
    "link",
    { name: /Studio/ },
  );
  expect(links).toHaveLength(1);
  expect(links[0].textContent).toContain("Studio A");
});

test("selected operation displays exact IDs, progress, public diagnostics and logs", async () => {
  preview("multiple-permissions");
  fireEvent.click(await screen.findByRole("link", { name: "Operations" }));
  expect(
    screen.getByRole("status", { name: "Loading operations…" }),
  ).toBeTruthy();
  fireEvent.click(
    await screen.findByRole("button", {
      name: /Build release.*9007199254740993/,
    }),
  );
  await screen.findByText(/9007199254740993 \/ 9007199254740995/);
  expect(screen.getByText("req_build")).toBeTruthy();
  expect(screen.getByText("Check the project directory.")).toBeTruthy();
  expect(screen.getByText("operation.failed")).toBeTruthy();
  expect(screen.queryByText(/private output/)).toBeNull();
});

test("archive and Undo share the notification center without adding pending requests", async () => {
  preview("studio&view=preview");
  fireEvent.click(
    await screen.findByRole("button", { name: "Archive Fix image validation" }),
  );
  const stack = within(
    await screen.findByRole("region", { name: "Notifications" }),
  );
  fireEvent.click(await stack.findByRole("button", { name: "Undo" }));
  await stack.findByText("Thread restored");
  fireEvent.click(screen.getByLabelText("Attention center (0)"));
  fireEvent.click(screen.getByRole("tab", { name: "Recent" }));
  const history = within(screen.getByRole("tabpanel"));
  expect(history.getByText("Thread archived")).toBeTruthy();
  expect(history.getByText("Thread restored")).toBeTruthy();
  expect(history.getAllByText("Fix image validation")).toHaveLength(2);
  expect(history.queryByRole("button", { name: "Undo" })).toBeNull();
});
