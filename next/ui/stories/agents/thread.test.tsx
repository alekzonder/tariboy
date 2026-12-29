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

test("the active agent opens a thread outside the personal list", async () => {
  render(<Working />);
  const input = await screen.findByPlaceholderText("Ask a follow-up");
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
  fireEvent.change(input, { target: { value: "Check the release notes." } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Check the release notes.", {
    selector: ".messages .bubble",
  });
  expect(screen.queryByText("Run with saved instructions")).toBeNull();
});

test("a fresh task opens a separate conversation", async () => {
  render(<IdleFresh />);
  const input = await screen.findByPlaceholderText("Ask a follow-up");
  fireEvent.change(input, { target: { value: "Review the installer." } });
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await screen.findByText("Review the installer.", {
    selector: ".messages .bubble",
  });
  expect(screen.queryByText(/Changing the model/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /^Threads:/ }));
  fireEvent.click(
    await within(await screen.findByRole("dialog")).findByText(
      "Preserve the timeout",
    ),
  );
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
  const dialog = within(await screen.findByRole("dialog"));
  expect(
    (await dialog.findByRole("button", { name: "Newer" })).hasAttribute(
      "disabled",
    ),
  ).toBe(true);
  fireEvent.click(await dialog.findByRole("button", { name: "Older" }));
  expect(await dialog.findByText("2 / 3")).toBeTruthy();
  expect(dialog.queryByText("Preserve the timeout")).toBeNull();
  expect(screen.getByText(/Changing the model resets/)).toBeTruthy();
  fireEvent.click(await dialog.findByRole("button", { name: "Older" }));
  await dialog.findByText("3 / 3");
  expect(
    dialog.getByRole("button", { name: "Older" }).hasAttribute("disabled"),
  ).toBe(true);
  fireEvent.click(dialog.getByText("Review the release notes"));
  fireEvent.click(screen.getByRole("button", { name: /^Threads:/ }));
  expect(await screen.findByText("3 / 3")).toBeTruthy();
});

test("returning from a run keeps its history page", async () => {
  render(<IdlePersistent />);
  fireEvent.click(await screen.findByText("Run history"));
  const dialog = within(await screen.findByRole("dialog"));
  fireEvent.click(await dialog.findByRole("button", { name: "Older" }));
  await dialog.findByText("2 / 3");
  const row = dialog.getAllByText(/^#/)[0];
  const title = row.textContent;
  fireEvent.click(row);
  fireEvent.click(await dialog.findByRole("button", { name: "Run history" }));
  expect(await dialog.findByText("2 / 3")).toBeTruthy();
  expect(dialog.getByText(title!)).toBeTruthy();
  fireEvent.click(dialog.getByRole("button", { name: "Newer" }));
  expect(await dialog.findByText("1 / 3")).toBeTruthy();
});
