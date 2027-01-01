import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
const task = {
  key: "DEV-42",
  queue: "DEV",
  title: "Verify reconnect",
  description: "",
  assignee: "mira",
  priority: "P2",
  status: "Open",
  importance: BigInt(1),
};
const props = {
  queue: "DEV",
  agents: ["mira"],
  server: "Studio B",
  close: vi.fn(),
};
import { Editor } from "./editor";

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};

afterEach(cleanup);

test("a subtask accepts signed importance and keeps the draft after invalid input", async () => {
  const user = userEvent.setup();
  const save = vi.fn();
  render(
    <Editor
      {...props}
      parent={task}

      save={save}
    />,
  );
  const submit = screen.getByRole("button", { name: "Create subtask" });
  const title = screen.getByLabelText("Title");
  await user.type(title, "   ");
  await user.click(submit);
  expect(document.activeElement).toBe(title);
  await user.type(title, "Retry");
  const importance = screen.getByLabelText("Importance");
  await user.clear(importance);
  await user.type(importance, "2.5");
  await user.click(submit);
  expect(document.activeElement).toBe(importance);
  expect(save).not.toHaveBeenCalled();
  await user.clear(importance);
  await user.type(importance, "-3");
  await user.click(submit);
  expect(save).toHaveBeenCalledWith({
    title: "Retry",
    description: "",
    assignee: "",
    priority: "P2",
    importance: BigInt(-3),
  });
});

test("a conflicting edit needs an explicit title choice before saving", async () => {
  const user = userEvent.setup();
  const save = vi.fn();
  render(
    <Editor
      {...props}
      task={task}
      save={save}
      conflict={{ ...task, title: task.title + " on staging" }}
    />,
  );
  const title = screen.getByLabelText("Title");
  await user.clear(title);
  await user.type(title, "Retry a lost request");
  await user.click(screen.getByRole("button", { name: "Save changes" }));
  expect(save).not.toHaveBeenCalled();
  expect(screen.getByDisplayValue("Retry a lost request")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Use server title" }));
  await user.click(screen.getByRole("button", { name: "Save changes" }));
  expect(save).toHaveBeenCalledWith(
    expect.objectContaining({
      title: task.title + " on staging",
      assignee: task.assignee,
    }),
  );
});

test("the signed limits are exact and overflow keeps the draft intact", async () => {
  const user = userEvent.setup();
  const save = vi.fn();
  render(<Editor {...props} task={task} save={save} />);
  const importance = screen.getByLabelText("Importance");
  const submit = screen.getByRole("button", { name: "Save changes" });
  for (const n of ["9223372036854775808", "-9223372036854775809"]) {
    await user.clear(importance);
    await user.type(importance, n);
    await user.click(submit);
    expect(screen.getByRole("alert")).toBeTruthy();
    expect(save).not.toHaveBeenCalled();
  }
  for (const n of ["9223372036854775807", "-9223372036854775808", "0"]) {
    await user.clear(importance);
    await user.type(importance, n);
    await user.click(submit);
    expect(save).toHaveBeenLastCalledWith(
      expect.objectContaining({ importance: BigInt(n) }),
    );
  }
});

test("reviewing one conflict cannot overwrite a subsequent update", async () => {
  const user = userEvent.setup(),
    save = vi.fn();
  const view = (version: bigint) => (
    <Editor
      {...props}
      task={task}
      save={save}
      conflict={{ ...task, title: "Remote", version }}
    />
  );
  const { rerender } = render(view(BigInt(2)));
  const submit = screen.getByRole("button", { name: "Save changes" });
  await user.click(submit);
  await user.click(screen.getByRole("button", { name: "Keep mine" }));
  rerender(view(BigInt(3)));
  await user.click(submit);
  expect(save).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "Keep mine" })).toBeTruthy();
});

test("editing only the priority preserves indented code and trailing whitespace", async () => {
  const user = userEvent.setup(),
    save = vi.fn();
  const description = "    echo hello\n    echo done  \n";
  render(<Editor {...props} task={{ ...task, description }} save={save} />);
  await user.selectOptions(screen.getByLabelText("Priority"), "P0");
  await user.click(screen.getByRole("button", { name: "Save changes" }));
  expect(save).toHaveBeenCalledWith(
    expect.objectContaining({ priority: "P0", description }),
  );
});
