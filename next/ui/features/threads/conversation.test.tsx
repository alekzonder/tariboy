import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { CompatibilityError, RpcError } from "@tariboy/client";
import {
  Completed,
  Failed,
  Interrupted,
  Preview,
  Permission,
  RunningTool,
  Sending,
  Stopping,
  Unknown,
  WaitingForReply,
  Streaming,
} from "./conversation.stories";

afterEach(cleanup);

test("Enter sends after composition and preserves new input while awaiting the reply", async () => {
  render(<Completed />);
  await screen.findByText("Respond");
  const input = screen.getByLabelText("Message");
  function type(value: string) {
    fireEvent.change(input, { target: { value } });
  }
  type("check");
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
  expect(screen.getByDisplayValue("check")).toBe(input);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.getByText("Sending…")).toBeTruthy();
  expect(screen.getByText("check").closest(".messages .bubble")).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Send" }).getAttribute("aria-busy"),
  ).toBe("true");
  expect(screen.queryByText("ready")).toBeNull();
  type("next draft");
  await act(async () => {});
  expect(screen.getByDisplayValue("next draft")).toBe(input);
  expect(screen.queryByText("Sending…")).toBeNull();
  expect(screen.getAllByText("check")).toHaveLength(1);
});

test("rejection allows editing without overwriting a new draft", async () => {
  render(<Failed />);
  await screen.findByText("Respond");
  expect(
    screen.getByText("Try a follow-up").closest(".messages .bubble"),
  ).toBeTruthy();
  const edit = screen.getByRole("button", { name: "Edit" });
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "another message" } });
  expect(edit.hasAttribute("disabled")).toBe(true);
  fireEvent.change(input, { target: { value: "" } });
  fireEvent.click(edit);
  expect(screen.getByDisplayValue("Try a follow-up")).toBe(
    document.activeElement,
  );
});

test("unknown delivery gives no immediate retry", async () => {
  render(<Unknown />);
  await screen.findByText("Respond");
  expect(screen.getByRole("alert").textContent).toContain(
    "Delivery status unknown",
  );
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
});

test.each([
  new CompatibilityError("Unavailable API"),
  new RangeError("Too many pending calls"),
  new RpcError(-32005, "Incompatible API"),
  new RpcError(-32601, "method not found"),
])("known refusal offers Edit and Retry for $message", async (error) => {
  render(<Preview delivery={{ text: "check", error }} />);
  await screen.findByText("Respond");
  expect(screen.getByRole("alert").textContent).toContain("Failed to send");
  for (const name of ["Edit", "Retry"]) {
    expect(screen.getByRole("button", { name }).hasAttribute("disabled")).toBe(
      false,
    );
  }
});

test("a long conversation keeps stream recovery instructions beside the composer", async () => {
  render(<Interrupted />);
  await screen.findByText("Reviewing file 40");
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "another message" } });
  expect(
    screen.getByRole("button", { name: "Send" }).hasAttribute("disabled"),
  ).toBe(true);
  const alert = screen.getByRole("alert");
  expect(alert.textContent).toContain("Reopen this thread");
  expect(input.closest(".compose")?.contains(alert)).toBe(true);
});
test("a pending follow-up owns the action until it is confirmed", async () => {
  render(<Preview status="permission" delivery={{ text: "follow-up" }} />);
  await screen.findByText("Respond");
  expect(
    screen.getByRole("button", { name: "Send" }).getAttribute("aria-busy"),
  ).toBe("true");
  expect(screen.queryByRole("button", { name: "Cancel turn" })).toBeNull();
});

test("loading a prior conversation does not advertise an empty ready thread", async () => {
  render(<Preview loading />);
  expect(await screen.findByText("Loading history…")).toBeTruthy();
  expect(screen.queryByText("ready")).toBeNull();
  expect(screen.getByLabelText("Message").getAttribute("placeholder")).not.toBe(
    "Send your first message",
  );
});

test("stopping a turn leaves a visible confirmation and a usable composer", async () => {
  render(<Preview status="generating" />);
  await screen.findByText("Respond");
  fireEvent.click(screen.getByRole("button", { name: "Cancel turn" }));
  expect(screen.getByText("Turn stopped · Ready")).toBeTruthy();
  expect(screen.queryByText("Generating")).toBeNull();
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "continue" } });
  expect(
    screen.getByRole("button", { name: "Send" }).hasAttribute("disabled"),
  ).toBe(false);
});

test("running tools use a readable status", async () => {
  render(<RunningTool />);
  expect(
    await screen.findByText("Read thread commands · Running"),
  ).toBeTruthy();
});

test("opening a starting session keeps history loading and the draft unsent", async () => {
  render(<Preview status="starting" />);
  await screen.findByText(/Earlier messages/);
  const input = screen.getByLabelText("Message");
  expect(input.getAttribute("placeholder")).toBe("Ask a follow-up");
  expect(
    screen.getByRole("status", { name: "Loading conversation…" }),
  ).toBeTruthy();
  fireEvent.change(input, { target: { value: "after launch" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.getByDisplayValue("after launch")).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Send" }).hasAttribute("disabled"),
  ).toBe(true);
});

test.each([
  ["Thinking", WaitingForReply],
  ["Generating", Streaming],
  ["Running tool", RunningTool],
  ["Cancelling…", Stopping],
  ["Sending…", Sending],
  ["Waiting for permission", Permission],
] as const)(
  "%s stays in the feed and falls back to the footer only out of view",
  async (label, Story) => {
    let visible: (value: boolean) => void;
    const disconnect = vi.fn();
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        constructor(
          callback: (entries: { isIntersecting: boolean }[]) => void,
        ) {
          this.notify = (isIntersecting: boolean) =>
            callback([{ isIntersecting }]);
        }
        notify: (value: boolean) => void;
        observe(node: Element) {
          if (node.getAttribute("role") === "status") visible = this.notify;
        }
        disconnect = disconnect;
      },
    );
    try {
      const { container, unmount } = render(<Story />);
      const status = await screen.findByText(label);
      expect(status.closest(".messages")).toBeTruthy();
      expect(status).toBe(screen.getByRole("status"));
      if (label === "Thinking")
        expect(status.previousElementSibling?.className).toBe("bubble");
      const footer = container.querySelector(".meta")!;
      expect(footer.querySelector(".progress-icon")).toBeNull();
      act(() => visible(false));
      expect(footer.textContent).toContain(label);
      expect(screen.getByRole("status")).toBe(status);
      act(() => visible(true));
      expect(footer.textContent).not.toContain(label);
      unmount();
      expect(disconnect).toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  },
);

test("streaming text replaces Thinking and keeps the active turn visible", async () => {
  render(<Streaming />);
  await screen.findByText("approval");
  expect(screen.queryByText("Thinking")).toBeNull();
  expect(screen.getByText("Generating").closest(".messages")).toBeTruthy();
});
