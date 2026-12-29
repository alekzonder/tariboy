import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import {
  FirstTask,
  Working,
  IdleFresh,
  IdlePersistent,
} from "./thread.stories";

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
});

async function inspector() {
  return within(await screen.findByRole("complementary", { name: "History" }));
}

test("the active agent opens a thread outside the personal list", async () => {
  render(<Working />);
  const input = await screen.findByPlaceholderText(
    "Ask a follow-up",
    {},
    { timeout: 4000 },
  );
  expect(screen.queryByText(/Iteration #/)).toBeNull();
  const personal = within(
    screen.getByRole("navigation", { name: "Recent threads" }),
  );
  expect(personal.queryByText("Preserve the timeout")).toBeNull();
  fireEvent.change(input, { target: { value: "Check the CLI too." } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Check the CLI too.", {
    selector: ".messages .bubble",
  });
});

test("the first message opens the agent conversation", async () => {
  render(<FirstTask />);
  const input = await screen.findByRole("textbox", { name: "Message" });
  const history = await inspector();
  await history.findByText("No threads yet.");
  fireEvent.change(input, { target: { value: "Check the release notes." } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Check the release notes.", {
    selector: ".messages .bubble",
  });
  await history.findByText("Check the release notes.");
  expect(screen.queryByText("Run saved instructions")).toBeNull();
});

test("a fresh task opens a separate conversation", async () => {
  render(<IdleFresh />);
  const input = await screen.findByPlaceholderText("Describe a new task");
  fireEvent.change(input, { target: { value: "Review the installer." } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Review the installer.", {
    selector: ".messages .bubble",
  });
  expect(screen.queryByText(/Changing the model/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /^Threads:/ }));
  fireEvent.click(await (await inspector()).findByText("Preserve the timeout"));
  await screen.findByText(/Changing the model resets/);
  expect(
    screen.queryByText("Review the installer.", { selector: ".bubble" }),
  ).toBeNull();
});

test("a persistent turn keeps the conversation uninterrupted", async () => {
  render(<IdlePersistent />);
  const input = await screen.findByPlaceholderText("Ask a follow-up");
  fireEvent.change(input, { target: { value: "Check the CLI too." } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByRole("button", { name: "Cancel turn" });
  expect(screen.queryByText(/Some live output/)).toBeNull();
  expect(screen.getByText(/Changing the model resets/)).toBeTruthy();
});

test("browsing thread pages keeps the active conversation until selection", async () => {
  render(<Working />);
  fireEvent.click(
    await screen.findByRole("button", { name: /^Threads: Preserve/ }),
  );
  const history = await inspector();
  expect(
    (await history.findByRole("button", { name: "Newer" })).hasAttribute(
      "disabled",
    ),
  ).toBe(true);
  fireEvent.click(await history.findByRole("button", { name: "Older" }));
  expect(await history.findByText("2 / 3")).toBeTruthy();
  expect(history.queryByText("Preserve the timeout")).toBeNull();
  expect(screen.getByText(/Changing the model resets/)).toBeTruthy();
  fireEvent.click(await history.findByRole("button", { name: "Older" }));
  await history.findByText("3 / 3");
  expect(
    history.getByRole("button", { name: "Older" }).hasAttribute("disabled"),
  ).toBe(true);
  const selected = history.getByText("Review the release notes");
  expect(document.activeElement).toBe(
    history
      .getAllByRole("button")
      .find((item) => item.classList.contains("item")),
  );
  fireEvent.click(selected);
  expect(
    screen.getByRole("button", { name: "Thread" }).getAttribute("aria-pressed"),
  ).toBe("true");
  fireEvent.click(screen.getByRole("button", { name: /^Threads:/ }));
  expect(await screen.findByText("3 / 3")).toBeTruthy();
});

test("inline history keeps independent cursors and restores focus from run logs", async () => {
  render(<IdlePersistent />);
  const history = await inspector();
  const button = (name: string | RegExp) =>
    history.findByRole("button", { name });
  const input = await screen.findByRole("textbox", { name: "Message" });
  fireEvent.change(input, { target: { value: "Verify the CLI." } });
  fireEvent.click(await button("Older"));
  await button(/Test the new shortcuts/);
  fireEvent.click(await button("Runs"));
  await history.findByText("1 / 3");
  fireEvent.click(await button("Older"));
  const run = await button(/^#48/);
  fireEvent.click(run);
  await history.findByRole("heading", { name: "Run #48" });
  fireEvent.click(await history.findByText("More details"));
  expect(history.getByText("Digest")).toBeTruthy();
  fireEvent.click(await button("View logs"));
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.keyDown(await button("Run details"), { key: "Escape" });
  fireEvent.keyDown(await button("Back to runs"), { key: "Escape" });
  expect(document.activeElement).toBe(run);
  expect(history.getByText("2 / 3")).toBeTruthy();
  fireEvent.click(await button("Newer"));
  await history.findByText("1 / 3");
  fireEvent.click(await button("Threads"));
  await button(/Test the new shortcuts/);
  expect(history.getByText("2 / 3")).toBeTruthy();
  expect(screen.getByDisplayValue("Verify the CLI.")).toBe(input);
});
