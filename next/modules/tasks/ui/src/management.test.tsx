import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { Management, type ManagementMode } from "./management";
const root = {
  key: "DEV-42",
  queue: "DEV",
  title: "Verify reconnect",
  description: "",
  assignee: "mira",
  priority: "P2",
  status: "Open",
};
const tasks = [
  root,
  ...["DEV-43", "DEV-44", "DEV-45"].map((key) => ({
    ...root,
    key,
    parent: root.key,
  })),
  { ...root, key: "DEV-46" },
  { ...root, key: "OPS-8", queue: "OPS" },
];

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
afterEach(cleanup);

function setup(mode: ManagementMode, queue = "DEV") {
  const save = vi.fn();
  render(
    <Management
      agents={["alice", "ben", "mira"]}
      mode={mode}
      rows={tasks}
      queue={queue}
      task={tasks[0]}
      replyModes={{ DEV: "manual", OPS: "automatic" }}
      owners={queue ? { DEV: ["ben"], OPS: [] } : {}}
      access={{}}
      close={vi.fn()}
      save={save}
    />,
  );
  return { user: userEvent.setup(), save };
}

test("queue creation validates prefixes before granting ownership", async () => {
  const { user, save } = setup("queues");
  await user.selectOptions(screen.getByLabelText("Queue"), "New queue");
  const prefix = screen.getByLabelText("Prefix");
  const create = screen.getByRole("button", { name: "Create queue" });
  for (const value of ["99", "DEV", "A".repeat(33)]) {
    await user.clear(prefix);
    await user.type(prefix, value);
    await user.click(create);
    expect(screen.getByRole("alert")).toBeTruthy();
    expect(save).not.toHaveBeenCalled();
  }
  await user.clear(prefix);
  await user.type(prefix, "QA2");
  await user.click(screen.getByRole("checkbox", { name: "alice" }));
  await user.click(create);
  expect(save.mock.calls[0][0].owners).toEqual({
    DEV: ["ben"],
    OPS: [],
    QA2: ["alice"],
  });
});

test("explicit access changes independently of ownership", async () => {
  const { user, save } = setup("access");
  await user.click(screen.getByRole("checkbox", { name: "alice" }));
  await user.click(screen.getByRole("button", { name: "Save access" }));
  expect(save.mock.calls[0][0].access).toEqual({ "DEV-42": ["alice"] });
});

test("a move excludes the entire branch and closed parents, retaining child links", async () => {
  const { user, save } = setup("move");
  expect(screen.queryByRole("option", { name: /DEV-4[2345]/ })).toBeNull();
  await user.selectOptions(screen.getByLabelText("Destination queue"), "OPS");
  await user.selectOptions(screen.getByLabelText("Parent task"), "OPS-8");
  await user.click(screen.getByRole("button", { name: "Move branch" }));
  const { rows } = save.mock.calls[0][0];
  expect(rows[0]).toMatchObject({
    key: "DEV-42",
    queue: "OPS",
    parent: "OPS-8",
  });
  expect(rows[1]).toMatchObject({
    key: "DEV-43",
    queue: "OPS",
    parent: "DEV-42",
  });
  expect(rows[4].queue).toBe("DEV");
});

test("an empty server opens directly on the first prefix", async () => {
  const { user, save } = setup("queues", "");
  await user.type(screen.getByLabelText("Prefix"), "OPS");
  await user.click(screen.getByRole("button", { name: "Create queue" }));
  expect(save.mock.calls[0][0]).toMatchObject({
    queue: "OPS",
    owners: { OPS: [] },
  });
});

test("a saved grant to a missing agent is visible instead of silently dropped", async () => {
  const save = vi.fn();
  render(
    <Management
      mode="access"
      task={root}
      rows={tasks}
      queue="DEV"
      owners={{ DEV: [] }}
      access={{ "DEV-42": ["retired"] }}
      agents={["mira"]}
      save={save}
      close={vi.fn()}
    />,
  );
  expect(
    (screen.getByRole("checkbox", { name: "retired" }) as HTMLInputElement)
      .checked,
  ).toBe(true);
  await userEvent.click(screen.getByRole("button", { name: "Save access" }));
  expect(save.mock.calls[0][0].access["DEV-42"]).toEqual(["retired"]);
});

test("reply automation follows the selected queue and explains comment permissions", async () => {
  const { user, save } = setup("queues");
  const mode = () =>
    screen.getByLabelText<HTMLSelectElement>("Reply automation");
  expect(mode().value).toBe("manual");
  await user.selectOptions(screen.getByLabelText("Queue"), "OPS");
  expect(mode().value).toBe("automatic");
  expect(screen.getByText(/Anyone who can comment can pause/)).toBeTruthy();
  await user.selectOptions(screen.getByLabelText("Queue"), "New queue");
  expect(mode().value).toBe("semi");
  await user.type(screen.getByLabelText("Prefix"), "TEST");
  await user.selectOptions(mode(), "manual");
  await user.click(screen.getByText("Create queue"));
  expect(save.mock.calls[0][0]).toMatchObject({
    queue: "TEST",
    replyMode: "manual",
  });
});
